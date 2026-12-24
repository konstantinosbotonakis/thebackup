package main

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/miekg/dns"
)

const maxZoneRecords = 4096
const maxZoneBytes = 2 << 20

var badZone = errors.New("DNS zone cannot be safely interpreted")
var dnsLabel = regexp.MustCompile(`^[a-z0-9_-]{1,63}$`)

type dnsRecord struct {
	Name string   `json:"dname"`
	Kind string   `json:"record_type"`
	TTL  uint32   `json:"ttl"`
	Data []string `json:"data"`
	Line *uint32  `json:"line_index,omitempty"`
}

type dnsZone struct {
	Serial    uint32
	Authority string
	Records   []dnsRecord
	Protected []string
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
}

func dnsDigest(v any) string {
	data, _ := json.Marshal(v)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func zoneName(name string) bool { return len(name) <= 253 && mailDomain.MatchString(name) }

func dnsName(name, zone string) string {
	if name == "@" {
		return zone + "."
	}
	if name == "" {
		return ""
	}
	if !strings.HasSuffix(name, ".") {
		name += "." + zone + "."
	}
	if name == "." {
		return name
	}
	if len(name) > 254 {
		return ""
	}
	name = strings.ToLower(name)
	for i, label := range strings.Split(strings.TrimSuffix(name, "."), ".") {
		if !(i == 0 && label == "*") && !dnsLabel.MatchString(label) {
			return ""
		}
	}
	return name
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

func (r *dnsRecord) normalize(zone string) bool {
	if !inZone(r.Name, zone) || r.TTL > 2147483647 || len(r.Data) == 0 {
		return false
	}
	for _, v := range r.Data {
		if !utf8.ValidString(v) || strings.IndexFunc(v, unicode.IsControl) >= 0 {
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
		r.Data[i] = dnsName(r.Data[i], zone)
		return r.Data[i] != "" && !strings.Contains(r.Data[i], "*")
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
		return nil, badZone
	}
	_, offset, err := dns.UnpackDomainName(packet[:end], 0)
	if err != nil || offset+10 > end {
		return nil, badZone
	}
	data := packet[offset+10 : end]
	if _, caa := rr.(*dns.CAA); caa {
		if len(data) < 2 || 2+int(data[1]) > len(data) {
			return nil, badZone
		}
		n := 2 + int(data[1])
		return []string{strconv.Itoa(int(data[0])), string(data[2:n]), string(data[n:])}, nil
	}
	var fields []string
	for len(data) > 0 {
		n := int(data[0]) + 1
		if n > len(data) {
			return nil, badZone
		}
		fields = append(fields, string(data[1:n]))
		data = data[n:]
	}
	return fields, nil
}

func archivedZone(zone string, raw []byte) (dnsZone, error) {
	var z dnsZone
	if !zoneName(zone) || len(raw) > maxZoneBytes || bytes.Contains(bytes.ToUpper(raw), []byte("$GENERATE")) {
		return z, badZone
	}
	parser := dns.NewZoneParser(bytes.NewReader(raw), zone+".", "")
	parser.SetIncludeAllowed(false)
	soa := false
	for rr, ok := parser.Next(); ok; rr, ok = parser.Next() {
		h := rr.Header()
		name := dnsName(h.Name, zone)
		if !inZone(name, zone) || h.Class != dns.ClassINET || len(z.Records)+len(z.Protected) >= maxZoneRecords {
			return z, badZone
		}
		record := dnsRecord{Name: name, Kind: dns.TypeToString[h.Rrtype], TTL: h.Ttl}
		switch v := rr.(type) {
		case *dns.SOA:
			if soa || name != zone+"." {
				return z, badZone
			}
			soa = true
			z.Serial = v.Serial
			continue
		case *dns.A:
			record.Data = []string{v.A.String()}
		case *dns.AAAA:
			record.Data = []string{v.AAAA.String()}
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
				return z, badZone
			}
			z.Protected = append(z.Protected, name)
			continue
		}
		if !record.normalize(zone) {
			return z, badZone
		}
		z.Records = append(z.Records, record)
	}
	if !soa || parser.Err() != nil {
		return z, badZone
	}
	return z, z.validate()
}

func currentZone(zone string, lines []dnsLine) (dnsZone, error) {
	var z dnsZone
	used := map[uint32]bool{}
	soa := false
	for _, l := range lines {
		if l.Type == "comment" || l.Type == "control" {
			continue
		}
		name := dnsName(string(l.Owner), zone)
		if l.Type != "record" || !inZone(name, zone) || l.Index == nil || used[*l.Index] || l.TTL == nil || len(l.Data) == 0 || len(used) >= maxZoneRecords {
			return z, badZone
		}
		used[*l.Index] = true
		if l.Kind == "SOA" {
			if soa || name != zone+"." || len(l.Data) != 7 {
				return z, badZone
			}
			serial, err := strconv.ParseUint(string(l.Data[2]), 10, 32)
			if err != nil {
				return z, badZone
			}
			z.Serial = uint32(serial)
			l.Index = nil
			l.Data = slices.Clone(l.Data)
			l.Data[2] = nil
			z.Authority = dnsDigest(l)
			soa = true
			continue
		}
		if l.Kind == "" {
			return z, badZone
		}
		if !editableDNS(l.Kind) {
			l.Index = nil
			z.Protected = append(z.Protected, name+" "+dnsDigest(l))
			continue
		}
		record := dnsRecord{Name: name, Kind: l.Kind, TTL: *l.TTL, Line: l.Index}
		for _, v := range l.Data {
			record.Data = append(record.Data, string(v))
		}
		if !record.normalize(zone) {
			return z, badZone
		}
		z.Records = append(z.Records, record)
	}
	if !soa {
		return z, badZone
	}
	return z, z.validate()
}

func recordOrder(a, b dnsRecord) int {
	if n := cmp.Compare(a.Name, b.Name); n != 0 {
		return n
	}
	if n := cmp.Compare(a.Kind, b.Kind); n != 0 {
		return n
	}
	return slices.Compare(a.Data, b.Data)
}

func (z *dnsZone) validate() error {
	slices.Sort(z.Protected)
	slices.SortFunc(z.Records, recordOrder)
	for i, r := range z.Records {
		if i > 0 {
			prev := z.Records[i-1]
			if prev.Name == r.Name && (r.Kind == "CNAME" || prev.Kind == "CNAME" || prev.Kind == r.Kind && (prev.TTL != r.TTL || slices.Equal(prev.Data, r.Data))) {
				return badZone
			}
		}
		if r.Kind == "CNAME" {
			i, _ := slices.BinarySearch(z.Protected, r.Name)
			if i < len(z.Protected) && (z.Protected[i] == r.Name || strings.HasPrefix(z.Protected[i], r.Name+" ")) {
				return badZone
			}
		}
	}
	return nil
}
