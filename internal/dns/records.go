package dns

import (
	"bytes"
	"cmp"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"

	"github.com/miekg/dns"
)

const maxZoneRecords = 4096
const maxZoneBytes = 2 << 20

var BadZone = refuse.New(http.StatusBadRequest, "DNS zone cannot be safely interpreted")
var Alias = refuse.New(http.StatusBadRequest, "A name with a CNAME record cannot have other records. Choose all changes of this name together.")
var dnsLabel = regexp.MustCompile(`^[a-z0-9_-]{1,63}$`)

type dnsRecord struct {
	Name string   `json:"dname"`
	Kind string   `json:"record_type"`
	TTL  uint32   `json:"ttl"`
	Data []string `json:"data"`
	Line *uint32  `json:"line_index,omitempty"`
}

func (r dnsRecord) key() recordKey { return recordKey{r.Name, r.Kind} }

type recordKey struct{ Name, Kind string }

type Zone struct {
	Serial    uint32
	Authority string
	Records   []dnsRecord
	Protected []string
	// Sets with a value that cannot be shown and written back exactly, such as
	// a text in an old encoding. They are protected as a whole.
	Unusual []recordKey `json:",omitempty"`
}

// UAPI encodes each field separately, including TXT chunks. []byte causes
// encoding/json to decode base64 and reject malformed input.
type dnsLine struct {
	Type  string
	Index *uint32 `json:"line_index"`
	Owner []byte  `json:"dname_b64"`
	Kind  string  `json:"record_type"`
	TTL   *uint32
	Data  [][]byte `json:"data_b64"`
	Text  []byte   `json:"text_b64,omitempty"`
}

// absolute completes a short name with the origin that applies to it. Without
// a known origin a short name has no meaning.
func absolute(name, origin string) string {
	switch {
	case name == "" || !strings.HasSuffix(name, ".") && origin == "":
		return ""
	case name == "@":
		name = origin + "."
	case !strings.HasSuffix(name, "."):
		name += "." + origin + "."
	}
	if len(name) > 254 {
		return ""
	}
	return strings.ToLower(name)
}

func plainName(name string) bool {
	if name == "." {
		return true
	}
	for i, label := range strings.Split(strings.TrimSuffix(name, "."), ".") {
		if !(i == 0 && label == "*") && !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func inZone(name, zone string) bool {
	return name == zone+"." || strings.HasSuffix(name, "."+zone+".")
}

func editableDNS(kind string) bool {
	switch kind {
	case "A", "AAAA", "CNAME", "MX", "TXT", "SRV", "CAA", "PTR":
		return true
	}
	return false
}

// normalize tells if the record can be compared, shown and written back exactly.
func (r *dnsRecord) normalize(zone, origin string) bool {
	if !plainName(r.Name) || r.TTL > 2147483647 || len(r.Data) == 0 {
		return false
	}
	for _, v := range r.Data {
		if !utf8.ValidString(v) || strings.IndexFunc(v, func(c rune) bool { return c != '\t' && unicode.IsControl(c) }) >= 0 {
			return false
		}
	}
	number := func(i, bits int) bool {
		v, err := strconv.ParseUint(r.Data[i], 10, bits)
		if err != nil {
			return false
		}
		r.Data[i] = strconv.FormatUint(v, 10)
		return true
	}
	host := func(i int) bool {
		r.Data[i] = absolute(r.Data[i], origin)
		return r.Data[i] != "" && plainName(r.Data[i]) && !strings.Contains(r.Data[i], "*")
	}
	switch r.Kind {
	case "A", "AAAA":
		ip, err := netip.ParseAddr(r.Data[0])
		if len(r.Data) != 1 || err != nil || ip.Zone() != "" || (r.Kind == "A") != ip.Is4() {
			return false
		}
		r.Data[0] = ip.String()
	case "CNAME", "PTR":
		return len(r.Data) == 1 && host(0) && (r.Kind != "CNAME" || r.Name != zone+"." && r.Name != r.Data[0])
	case "MX":
		return len(r.Data) == 2 && number(0, 16) && host(1)
	case "SRV":
		return len(r.Data) == 4 && number(0, 16) && number(1, 16) && number(2, 16) && host(3)
	case "CAA":
		return len(r.Data) == 3 && number(0, 8) && dnsLabel.MatchString(strings.ToLower(r.Data[1]))
	case "TXT":
		size := 0
		for _, v := range r.Data {
			if len(v) > 255 {
				return false
			}
			size += len(v) + 1
		}
		return size <= 65535
	default:
		return false
	}
	return true
}

// Read the wire bytes so escaped quotes and decimal escapes in a BIND
// file become literal text. Keep separate TXT character strings intact.
func textFields(rr dns.RR) ([]string, error) {
	packet := make([]byte, min(dns.Len(rr), 65535))
	end, err := dns.PackRR(rr, packet, 0, nil, false)
	if err != nil {
		return nil, BadZone
	}
	_, offset, err := dns.UnpackDomainName(packet[:end], 0)
	if err != nil || offset+10 > end {
		return nil, BadZone
	}
	data := packet[offset+10 : end]
	if _, caa := rr.(*dns.CAA); caa {
		if len(data) < 2 || 2+int(data[1]) > len(data) {
			return nil, BadZone
		}
		n := 2 + int(data[1])
		return []string{strconv.Itoa(int(data[0])), string(data[2:n]), string(data[n:])}, nil
	}
	var fields []string
	for len(data) > 0 {
		n := int(data[0]) + 1
		if n > len(data) {
			return nil, BadZone
		}
		fields = append(fields, string(data[1:n]))
		data = data[n:]
	}
	return fields, nil
}

func archivedZone(zone string, raw []byte) (Zone, error) {
	var z Zone
	if !plan.ZoneName(zone) || len(raw) > maxZoneBytes || bytes.Contains(bytes.ToUpper(raw), []byte("$GENERATE")) {
		return z, BadZone
	}
	parser := dns.NewZoneParser(bytes.NewReader(raw), zone+".", "")
	parser.SetIncludeAllowed(false)
	soa := false
	for rr, ok := parser.Next(); ok; rr, ok = parser.Next() {
		h := rr.Header()
		name := absolute(h.Name, zone)
		if !inZone(name, zone) || h.Class != dns.ClassINET || len(z.Records)+len(z.Protected) >= maxZoneRecords {
			return z, BadZone
		}
		record := dnsRecord{Name: name, Kind: dns.TypeToString[h.Rrtype], TTL: h.Ttl}
		switch v := rr.(type) {
		case *dns.SOA:
			if soa || name != zone+"." {
				return z, BadZone
			}
			soa = true
			z.Serial = v.Serial
			continue
		case *dns.A:
			record.Data = []string{v.A.String()}
		case *dns.AAAA:
			// The usual text form of net.IP drops the prefix of a mapped address.
			addr, _ := netip.AddrFromSlice(v.AAAA)
			record.Data = []string{addr.String()}
		case *dns.CNAME:
			record.Data = []string{v.Target}
		case *dns.PTR:
			record.Data = []string{v.Ptr}
		case *dns.MX:
			record.Data = []string{strconv.Itoa(int(v.Preference)), v.Mx}
		case *dns.SRV:
			record.Data = []string{strconv.Itoa(int(v.Priority)), strconv.Itoa(int(v.Weight)), strconv.Itoa(int(v.Port)), v.Target}
		case *dns.TXT, *dns.CAA:
			data, err := textFields(rr)
			if err != nil {
				return z, err
			}
			record.Data = data
		default:
			if editableDNS(record.Kind) {
				return z, BadZone
			}
			z.Protected = append(z.Protected, name)
			continue
		}
		if !record.normalize(zone, zone) {
			z.Unusual = append(z.Unusual, recordKey{name, record.Kind})
		}
		z.Records = append(z.Records, record)
	}
	if !soa || parser.Err() != nil {
		return z, BadZone
	}
	z.settle(func(r dnsRecord) string { return r.Name })
	// Name servers merge a record that appears twice.
	z.Records = slices.CompactFunc(z.Records, func(a, b dnsRecord) bool { return a.key() == b.key() && slices.Equal(a.Data, b.Data) })
	return z, nil
}

func currentZone(zone string, lines []dnsLine) (Zone, error) {
	var z Zone
	sealed := map[uint32]string{} // What stands for the record of a line when it is protected.
	soa := false
	origin := zone
	for _, l := range lines {
		if l.Type == "comment" || l.Type == "control" {
			// cPanel gives names as they stand in the file. Only full names
			// are certain below the origin of another name.
			if field := strings.Fields(string(l.Text)); l.Type == "control" && len(field) > 1 && strings.EqualFold(field[0], "$ORIGIN") {
				origin = zone
				if !strings.EqualFold(field[1], zone+".") {
					origin = ""
				}
			}
			continue
		}
		name := absolute(string(l.Owner), origin)
		if l.Type != "record" || !inZone(name, zone) || l.Index == nil || sealed[*l.Index] != "" || l.TTL == nil || len(l.Data) == 0 || len(sealed) >= maxZoneRecords {
			return z, BadZone
		}
		index := l.Index
		l.Index = nil
		sealed[*index] = name + " " + system.ReviewDigest(l)
		if l.Kind == "SOA" {
			if soa || name != zone+"." || len(l.Data) != 7 {
				return z, BadZone
			}
			serial, err := strconv.ParseUint(string(l.Data[2]), 10, 32)
			if err != nil {
				return z, BadZone
			}
			z.Serial = uint32(serial)
			l.Data = slices.Clone(l.Data)
			l.Data[2] = nil
			z.Authority = system.ReviewDigest(l)
			soa = true
			continue
		}
		if l.Kind == "" {
			return z, BadZone
		}
		if !editableDNS(l.Kind) {
			z.Protected = append(z.Protected, sealed[*index])
			continue
		}
		record := dnsRecord{Name: name, Kind: l.Kind, TTL: *l.TTL, Line: index}
		for _, v := range l.Data {
			record.Data = append(record.Data, string(v))
		}
		if !record.normalize(zone, origin) {
			z.Unusual = append(z.Unusual, record.key())
		}
		z.Records = append(z.Records, record)
	}
	if !soa {
		return z, BadZone
	}
	z.settle(func(r dnsRecord) string { return sealed[*r.Line] })
	return z, nil
}

func (k recordKey) compare(other recordKey) int {
	return cmp.Or(cmp.Compare(k.Name, other.Name), cmp.Compare(k.Kind, other.Kind))
}

func recordOrder(a, b dnsRecord) int {
	return cmp.Or(a.key().compare(b.key()), slices.Compare(a.Data, b.Data), cmp.Compare(a.TTL, b.TTL))
}

// settle moves the sets with unusual values to the protected records and puts
// everything in a fixed order.
func (z *Zone) settle(protect func(dnsRecord) string) {
	slices.SortFunc(z.Unusual, recordKey.compare)
	z.Unusual = slices.Compact(z.Unusual)
	z.Records = slices.DeleteFunc(z.Records, func(r dnsRecord) bool {
		unusual := z.unusual(r.key())
		if unusual {
			z.Protected = append(z.Protected, protect(r))
		}
		return unusual
	})
	slices.Sort(z.Protected)
	slices.SortFunc(z.Records, recordOrder)
}

func (z Zone) unusual(key recordKey) bool {
	_, found := slices.BinarySearchFunc(z.Unusual, key, recordKey.compare)
	return found
}

// aliasConflict finds a changed name that has a CNAME beside anything else.
func (z Zone) aliasConflict(changes []Change) bool {
	alias, total := map[string]bool{}, map[string]int{}
	for _, r := range z.Records {
		total[r.Name]++
		alias[r.Name] = alias[r.Name] || r.Kind == "CNAME"
	}
	for _, p := range z.Protected {
		name, _, _ := strings.Cut(p, " ")
		total[name]++
	}
	return slices.ContainsFunc(changes, func(c Change) bool { return alias[c.Name] && total[c.Name] > 1 })
}
