package mail

import (
	"mime"
	"strings"
	"unicode"

	"thebackup/internal/refuse"
)

type MessageHeader struct {
	Key, Subject, From string
	Received           int64
	Bytes              int64
	UID                uint32 `json:"-"`
}
type MessagePage struct {
	Messages []MessageHeader
	Next     uint32
}

// ReadableHeader prefers the text from Dovecot, which knows the older Greek and
// other encodings. A version without that text leaves it empty.
func ReadableHeader(text, raw string) string {
	if text != "" {
		return printable(text)
	}
	return CleanHeader(raw)
}

func CleanHeader(value string) string {
	decoded, err := new(mime.WordDecoder).DecodeHeader(value)
	if err == nil {
		value = decoded
	}
	return printable(value)
}

func printable(value string) string {
	var b strings.Builder
	for _, c := range value {
		if b.Len() >= 512 {
			break
		}
		if unicode.IsControl(c) || unicode.Is(unicode.Cf, c) {
			c = ' '
		}
		b.WriteRune(c)
	}
	return strings.TrimSpace(b.String())
}

func (m Index) SelectMessage(key string) (Index, error) {
	for _, msg := range m.Messages {
		if msg.Selector() == key {
			return Index{Count: 1, Messages: []Message{msg}, byFolder: m.byFolder, signatures: map[[32]byte]int{msg.Key: 1}}, nil
		}
	}
	return Index{}, refuse.Missing
}
