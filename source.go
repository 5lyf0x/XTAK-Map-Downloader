package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

const (
	defaultWorkers = 4
	maxWorkers     = 128
)

type Source struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	URL         string `json:"url"`
	Min         int    `json:"minZoom"`
	Max         int    `json:"maxZoom"`
	Format      string `json:"format"`
	Scheme      string `json:"scheme"`
	Attribution string `json:"attribution"`
	Allowed     bool   `json:"allowed"`
	Workers     int    `json:"workers"`
}

var badXML = regexp.MustCompile(`(?i)<!\s*(DOCTYPE|ENTITY)`)
var tokenRE = regexp.MustCompile(`\{[zxys]\}`)

func shortID(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))[:32] }
func safeName(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, s)
	s = strings.Trim(s, " .")
	if s == "" {
		s = "Unnamed"
	}
	if len([]rune(s)) > 100 {
		s = string([]rune(s)[:100])
	}
	base := strings.ToUpper(strings.Split(s, ".")[0])
	if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || regexp.MustCompile(`^(COM|LPT)[1-9]$`).MatchString(base) {
		s = "_" + s
	}
	return s
}
func validateSource(s Source) (Source, error) {
	s.Name = strings.TrimSpace(s.Name)
	if s.Name == "" || len([]rune(s.Name)) > 120 || strings.ContainsAny(s.Name, "/\\") || strings.IndexFunc(s.Name, unicode.IsControl) >= 0 {
		return s, fmt.Errorf("invalid map source name")
	}
	s.URL = strings.ReplaceAll(strings.TrimSpace(s.URL), "{$", "{")
	if len(s.URL) > 2048 || strings.IndexFunc(s.URL, unicode.IsSpace) >= 0 {
		return s, fmt.Errorf("invalid URL length or whitespace")
	}
	for _, p := range []string{"{z}", "{x}", "{y}"} {
		if !strings.Contains(s.URL, p) {
			return s, fmt.Errorf("URL must contain {z}, {x}, {y}")
		}
	}
	if strings.ContainsAny(tokenRE.ReplaceAllString(s.URL, ""), "{}") {
		return s, fmt.Errorf("unsupported URL placeholder")
	}
	u, e := url.Parse(tokenRE.ReplaceAllString(s.URL, "0"))
	if e != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return s, fmt.Errorf("use HTTP(S) URL without embedded credentials or fragment")
	}
	if e = validZoom(s.Min, s.Max); e != nil {
		return s, e
	}
	s.Format = strings.ToLower(s.Format)
	if s.Format == "jpeg" {
		s.Format = "jpg"
	}
	if s.Format != "png" && s.Format != "jpg" && s.Format != "webp" {
		return s, fmt.Errorf("only PNG/JPEG/WebP supported")
	}
	s.Scheme = strings.ToLower(s.Scheme)
	if s.Scheme != "xyz" && s.Scheme != "tms" {
		return s, fmt.Errorf("scheme must be XYZ or TMS")
	}
	if s.Workers < 1 {
		s.Workers = defaultWorkers
	}
	if s.Workers > maxWorkers {
		return s, fmt.Errorf("workers must be 1–%d", maxWorkers)
	}
	if len([]rune(s.Attribution)) > 500 {
		s.Attribution = string([]rune(s.Attribution)[:500])
	}
	s.ID = shortID(s.URL + "\n" + s.Scheme + "\n" + s.Format)
	return s, nil
}
func parseXML(b []byte) (Source, error) {
	s := Source{Min: 0, Max: 19, Scheme: "xyz", Format: "png", Workers: defaultWorkers}
	if len(b) > 131072 || badXML.Match(b) || bytes.Contains(b, []byte{0}) {
		return s, fmt.Errorf("XML too large or prohibited declarations / encoding")
	}
	d := xml.NewDecoder(bytes.NewReader(b))
	var root struct {
		XMLName  xml.Name
		Children []struct {
			XMLName xml.Name
			Text    string `xml:",chardata"`
		} `xml:",any"`
	}
	if e := d.Decode(&root); e != nil {
		return s, e
	}
	for {
		t, e := d.Token()
		if e == io.EOF {
			break
		}
		if e != nil {
			return s, e
		}
		if _, ok := t.(xml.StartElement); ok {
			return s, fmt.Errorf("multiple XML roots")
		}
	}
	if !strings.EqualFold(root.XMLName.Local, "customMapSource") {
		return s, fmt.Errorf("expected customMapSource XML")
	}
	m := map[string]string{}
	for _, c := range root.Children {
		m[strings.ToLower(c.XMLName.Local)] = strings.TrimSpace(c.Text)
	}
	if v, ok := m["tilesize"]; ok && v != "256" {
		return s, fmt.Errorf("only 256-pixel tiles supported")
	}
	s.Name = m["name"]
	s.URL = m["url"]
	for k, p := range map[string]*int{"minzoom": &s.Min, "maxzoom": &s.Max} {
		if v, ok := m[k]; ok {
			n, e := strconv.Atoi(v)
			if e != nil {
				return s, e
			}
			*p = n
		}
	}
	if v, ok := m["tiletype"]; ok {
		s.Format = v
	}
	if strings.EqualFold(m["invertedy"], "true") {
		s.Scheme = "tms"
	}
	if v, ok := m["tilescheme"]; ok {
		s.Scheme = v
	}
	if v, ok := m["scheme"]; ok {
		s.Scheme = v
	}
	s.Attribution = m["attribution"]
	if _, ok := m["attribution"]; !ok {
		s.Attribution = m["copyright"]
	}
	return validateSource(s)
}
func (s Source) tileURL(z int, x, y int64) string {
	if s.Scheme == "tms" {
		y = (int64(1) << z) - 1 - y
	}
	return strings.NewReplacer("{z}", strconv.Itoa(z), "{x}", num(x), "{y}", num(y), "{s}", "a").Replace(s.URL)
}
func (s Source) xml() []byte {
	v := struct {
		XMLName     xml.Name `xml:"customMapSource"`
		Name        string   `xml:"name"`
		URL         string   `xml:"url"`
		Min         int      `xml:"minZoom"`
		Max         int      `xml:"maxZoom"`
		Type        string   `xml:"tileType"`
		Size        int      `xml:"tileSize"`
		Scheme      string   `xml:"scheme"`
		Attribution string   `xml:"attribution"`
	}{Name: s.Name, URL: s.URL, Min: s.Min, Max: s.Max, Type: s.Format, Size: 256, Scheme: s.Scheme, Attribution: s.Attribution}
	b, _ := xml.MarshalIndent(v, "", "  ")
	return append([]byte(xml.Header), b...)
}
func validateImage(b []byte, fmtWant string) error {
	if len(b) < 12 {
		return fmt.Errorf("short image")
	}
	if fmtWant == "webp" {
		if string(b[:4]) != "RIFF" || string(b[8:12]) != "WEBP" || int64(binary.LittleEndian.Uint32(b[4:8]))+8 != int64(len(b)) {
			return fmt.Errorf("invalid WebP container")
		}
		w, h := 0, 0
		for i := 12; i+8 <= len(b); {
			n := int(binary.LittleEndian.Uint32(b[i+4 : i+8]))
			if n < 0 || n > len(b)-i-8 {
				return fmt.Errorf("invalid WebP chunk")
			}
			p := b[i+8 : i+8+n]
			switch string(b[i : i+4]) {
			case "VP8X":
				if n >= 10 {
					w = 1 + int(p[4]) + (int(p[5]) << 8) + (int(p[6]) << 16)
					h = 1 + int(p[7]) + (int(p[8]) << 8) + (int(p[9]) << 16)
				}
			case "VP8 ":
				if n >= 10 && bytes.Equal(p[3:6], []byte{0x9d, 1, 0x2a}) {
					w = int(binary.LittleEndian.Uint16(p[6:8]) & 0x3fff)
					h = int(binary.LittleEndian.Uint16(p[8:10]) & 0x3fff)
				}
			case "VP8L":
				if n >= 5 && p[0] == 0x2f {
					v := binary.LittleEndian.Uint32(p[1:5])
					w = int(v&0x3fff) + 1
					h = int((v>>14)&0x3fff) + 1
				}
			}
			i += 8 + n + n%2
		}
		if w != 256 || h != 256 {
			return fmt.Errorf("WebP tile must be 256×256")
		}
		return nil
	}
	cfg, kind, e := image.DecodeConfig(bytes.NewReader(b))
	if e != nil {
		return e
	}
	if kind == "jpeg" {
		kind = "jpg"
	}
	if cfg.Width != 256 || cfg.Height != 256 || kind != fmtWant {
		return fmt.Errorf("unexpected tile format or dimensions: %s %dx%d", kind, cfg.Width, cfg.Height)
	}
	_, _, e = image.Decode(bytes.NewReader(b))
	return e
}
