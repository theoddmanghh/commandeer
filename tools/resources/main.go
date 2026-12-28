// Draws the logo and writes logo.png and app_windows_amd64.syso (icon, version details and
// manifest for the Windows build). Run from the repo root: go run ./tools/resources
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
	"regexp"
	"unicode/utf16"
)

type shape struct {
	x0, y0, x1, y1, r float64 // rounded box on a 256x256 canvas
	c                 color.NRGBA
}

var (
	white = color.NRGBA{255, 255, 255, 255}
	black = color.NRGBA{10, 13, 28, 255}
	// A lit monitor and a black one.
	shapes = []shape{
		{65, 150, 81, 174, 0, white}, {45, 170, 101, 182, 6, white}, {24, 74, 122, 154, 12, white},
		{175, 150, 191, 174, 0, black}, {155, 170, 211, 182, 6, black}, {134, 74, 232, 154, 12, black},
	}
)

func (s shape) has(x, y float64) bool {
	dx := math.Max(math.Max(s.x0+s.r-x, x-(s.x1-s.r)), 0)
	dy := math.Max(math.Max(s.y0+s.r-y, y-(s.y1-s.r)), 0)
	return x >= s.x0 && x <= s.x1 && y >= s.y0 && y <= s.y1 && (s.r == 0 || dx*dx+dy*dy <= s.r*s.r)
}

func at(x, y float64) color.NRGBA {
	if !(shape{0, 0, 256, 256, 56, white}).has(x, y) {
		return color.NRGBA{}
	}
	t := (x + y) / 512
	mix := func(a, b float64) uint8 { return uint8(a + (b-a)*t) }
	c := color.NRGBA{mix(56, 99), mix(132, 60), mix(255, 235), 255}
	for _, s := range shapes {
		if s.has(x, y) {
			c = s.c
		}
	}
	return c
}

func draw(n int) []byte {
	const ss = 8
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	for py := 0; py < n; py++ {
		for px := 0; px < n; px++ {
			var r, g, b, a float64
			for i := 0; i < ss*ss; i++ {
				c := at((float64(px)+(float64(i%ss)+.5)/ss)*256/float64(n), (float64(py)+(float64(i/ss)+.5)/ss)*256/float64(n))
				if c.A > 0 {
					r, g, b, a = r+float64(c.R), g+float64(c.G), b+float64(c.B), a+1
				}
			}
			if a > 0 {
				img.SetNRGBA(px, py, color.NRGBA{uint8(r / a), uint8(g / a), uint8(b / a), uint8(a * 255 / (ss * ss))})
			}
		}
	}
	var buf bytes.Buffer
	check(png.Encode(&buf, img))
	return buf.Bytes()
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func put(b *bytes.Buffer, v ...any) {
	for _, x := range v {
		check(binary.Write(b, binary.LittleEndian, x))
	}
}

func pad(b *bytes.Buffer, n int) {
	for b.Len()%n != 0 {
		b.WriteByte(0)
	}
}

// block writes one VERSIONINFO node: length, value length, type, key, value, children.
func block(key string, text bool, val []byte, kids ...[]byte) []byte {
	var b bytes.Buffer
	n, typ := len(val), uint16(0)
	if text {
		n, typ = n/2, 1
	}
	put(&b, uint16(0), uint16(n), typ, wide(key))
	pad(&b, 4)
	b.Write(val)
	for _, k := range kids {
		pad(&b, 4)
		b.Write(k)
	}
	out := b.Bytes()
	binary.LittleEndian.PutUint16(out, uint16(len(out)))
	return out
}

func wide(s string) []uint16 { return append(utf16.Encode([]rune(s)), 0) }

func versionInfo(v string) []byte {
	var p [3]uint16
	_, err := fmt.Sscanf(v, "%d.%d.%d", &p[0], &p[1], &p[2])
	check(err)
	ms, ls := uint32(p[0])<<16|uint32(p[1]), uint32(p[2])<<16
	var fixed bytes.Buffer
	put(&fixed, uint32(0xFEEF04BD), uint32(0x10000), ms, ls, ms, ls, uint32(0x3F), uint32(0), uint32(0x40004), uint32(1), uint32(0), uint32(0), uint32(0))
	str := func(k, s string) []byte {
		var b bytes.Buffer
		put(&b, wide(s))
		return block(k, true, b.Bytes())
	}
	return block("VS_VERSION_INFO", false, fixed.Bytes(),
		block("StringFileInfo", true, nil, block("040904B0", true, nil,
			str("FileDescription", "Commandeer"), str("FileVersion", v),
			str("OriginalFilename", "Commandeer.exe"), str("ProductName", "Commandeer"), str("ProductVersion", v))),
		block("VarFileInfo", true, nil, block("Translation", false, []byte{0x09, 0x04, 0xB0, 0x04})))
}

type res struct {
	typ, id uint32
	data    []byte
}

// syso builds a COFF object with one .rsrc section. rs must be sorted by type, then id.
func syso(rs []res) []byte {
	type group struct {
		typ   uint32
		items []res
	}
	var gs []group
	for _, r := range rs {
		if len(gs) == 0 || gs[len(gs)-1].typ != r.typ {
			gs = append(gs, group{typ: r.typ})
		}
		g := &gs[len(gs)-1]
		g.items = append(g.items, r)
	}
	// Order: type table, one id table per type, one language table per item, data entries, data.
	idAt := 16 + 8*len(gs)
	langAt := idAt + 16*len(gs) + 8*len(rs)
	entryAt := langAt + 24*len(rs)
	dataAt := entryAt + 16*len(rs)
	dir := func(b *bytes.Buffer, n int) { put(b, uint32(0), uint32(0), uint32(0), uint16(0), uint16(n)) }
	var sec, ids, langs, entries, data bytes.Buffer
	var relocs []uint32
	dir(&sec, len(gs))
	i := 0
	for _, g := range gs {
		put(&sec, g.typ, uint32(idAt+ids.Len())|1<<31)
		dir(&ids, len(g.items))
		for _, r := range g.items {
			put(&ids, r.id, uint32(langAt+24*i)|1<<31)
			dir(&langs, 1)
			put(&langs, uint32(1033), uint32(entryAt+16*i))
			relocs = append(relocs, uint32(entryAt+16*i))
			put(&entries, uint32(dataAt+data.Len()), uint32(len(r.data)), uint32(0), uint32(0))
			data.Write(r.data)
			pad(&data, 8)
			i++
		}
	}
	for _, b := range []*bytes.Buffer{&ids, &langs, &entries, &data} {
		sec.Write(b.Bytes())
	}
	const head = 20 + 40
	var o bytes.Buffer
	relAt := head + sec.Len()
	put(&o, uint16(0x8664), uint16(1), uint32(0), uint32(relAt+10*len(relocs)), uint32(1), uint16(0), uint16(0))
	put(&o, [8]byte{'.', 'r', 's', 'r', 'c'}, uint32(0), uint32(0), uint32(sec.Len()), uint32(head), uint32(relAt), uint32(0), uint16(len(relocs)), uint16(0), uint32(0x40000040))
	o.Write(sec.Bytes())
	for _, r := range relocs {
		put(&o, r, uint32(0), uint16(3)) // IMAGE_REL_AMD64_ADDR32NB
	}
	put(&o, [8]byte{'.', 'r', 's', 'r', 'c'}, uint32(0), uint16(1), uint16(0), uint8(3), uint8(0), uint32(4))
	return o.Bytes()
}

func main() {
	src, err := os.ReadFile("version.go")
	check(err)
	m := regexp.MustCompile(`version = "([^"]+)"`).FindSubmatch(src)
	if m == nil {
		log.Fatal("no version in version.go")
	}
	manifest, err := os.ReadFile("app.manifest")
	check(err)
	check(os.WriteFile("logo.png", draw(512), 0o644))

	sizes := []int{16, 20, 24, 32, 40, 48, 64, 256}
	var rs []res
	var grp bytes.Buffer
	put(&grp, uint16(0), uint16(1), uint16(len(sizes)))
	for i, n := range sizes {
		p := draw(n)
		put(&grp, uint8(n), uint8(n), uint8(0), uint8(0), uint16(1), uint16(32), uint32(len(p)), uint16(i+1)) // 256 wraps to 0, as the format wants
		rs = append(rs, res{3, uint32(i + 1), p})
	}
	rs = append(rs, res{14, 1, grp.Bytes()}, res{16, 1, versionInfo(string(m[1]))}, res{24, 1, manifest})
	check(os.WriteFile("app_windows_amd64.syso", syso(rs), 0o644))
}
