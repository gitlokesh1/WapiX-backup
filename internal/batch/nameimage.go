package batch

// Naam-wali photo (name_image): server par hi PNG banta hai —
// gehra neela background, beech me recipient ka naam bade safed
// aksharon me. Koi bahari font file nahi hai, isliye akshar
// rekhaon (strokes) se bante hain: A-Z, 0-9 aur kuch nishan.
// Doosri lipi (Devanagari/Chinese) ke akshar isme nahi bante —
// aisa naam ho to number dikhega, ye seema imaandaari se yahin
// likhi hai. Naam lamba ho to akshar chhote ho jaate hain.

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"
)

// stroke akshar ki ek rekha hai: grid (0..4 chauda, 0..6 uncha)
// ke do binduon ke beech.
type stroke struct{ x1, y1, x2, y2 float64 }

// glyphs har akshar ki rekhaein hain.
var glyphs = map[rune][]stroke{
	'A':  {{0, 6, 2, 0}, {2, 0, 4, 6}, {1, 4, 3, 4}},
	'B':  {{0, 0, 0, 6}, {0, 0, 3, 0}, {3, 0, 4, 1.5}, {4, 1.5, 3, 3}, {3, 3, 0, 3}, {3, 3, 4, 4.5}, {4, 4.5, 3, 6}, {3, 6, 0, 6}},
	'C':  {{4, 1, 2.5, 0}, {2.5, 0, 1, 0.5}, {1, 0.5, 0, 2}, {0, 2, 0, 4}, {0, 4, 1, 5.5}, {1, 5.5, 2.5, 6}, {2.5, 6, 4, 5}},
	'D':  {{0, 0, 0, 6}, {0, 0, 2.5, 0}, {2.5, 0, 4, 2}, {4, 2, 4, 4}, {4, 4, 2.5, 6}, {2.5, 6, 0, 6}},
	'E':  {{4, 0, 0, 0}, {0, 0, 0, 6}, {0, 6, 4, 6}, {0, 3, 3, 3}},
	'F':  {{4, 0, 0, 0}, {0, 0, 0, 6}, {0, 3, 3, 3}},
	'G':  {{4, 1, 2.5, 0}, {2.5, 0, 1, 0.5}, {1, 0.5, 0, 2}, {0, 2, 0, 4}, {0, 4, 1, 5.5}, {1, 5.5, 3, 6}, {3, 6, 4, 4.5}, {4, 4.5, 4, 3.5}, {4, 3.5, 2.5, 3.5}},
	'H':  {{0, 0, 0, 6}, {4, 0, 4, 6}, {0, 3, 4, 3}},
	'I':  {{1, 0, 3, 0}, {2, 0, 2, 6}, {1, 6, 3, 6}},
	'J':  {{4, 0, 4, 4.5}, {4, 4.5, 3, 6}, {3, 6, 1, 6}, {1, 6, 0, 4.5}},
	'K':  {{0, 0, 0, 6}, {4, 0, 0, 3.5}, {1.2, 2.6, 4, 6}},
	'L':  {{0, 0, 0, 6}, {0, 6, 4, 6}},
	'M':  {{0, 6, 0, 0}, {0, 0, 2, 3}, {2, 3, 4, 0}, {4, 0, 4, 6}},
	'N':  {{0, 6, 0, 0}, {0, 0, 4, 6}, {4, 6, 4, 0}},
	'O':  {{1, 0, 3, 0}, {3, 0, 4, 1.5}, {4, 1.5, 4, 4.5}, {4, 4.5, 3, 6}, {3, 6, 1, 6}, {1, 6, 0, 4.5}, {0, 4.5, 0, 1.5}, {0, 1.5, 1, 0}},
	'P':  {{0, 6, 0, 0}, {0, 0, 3, 0}, {3, 0, 4, 1.5}, {4, 1.5, 3, 3}, {3, 3, 0, 3}},
	'Q':  {{1, 0, 3, 0}, {3, 0, 4, 1.5}, {4, 1.5, 4, 4.5}, {4, 4.5, 3, 6}, {3, 6, 1, 6}, {1, 6, 0, 4.5}, {0, 4.5, 0, 1.5}, {0, 1.5, 1, 0}, {2.5, 4, 4, 6}},
	'R':  {{0, 6, 0, 0}, {0, 0, 3, 0}, {3, 0, 4, 1.5}, {4, 1.5, 3, 3}, {3, 3, 0, 3}, {2, 3, 4, 6}},
	'S':  {{4, 1, 2.5, 0}, {2.5, 0, 1, 0.5}, {1, 0.5, 0.5, 1.5}, {0.5, 1.5, 1.5, 2.8}, {1.5, 2.8, 3, 3.4}, {3, 3.4, 3.5, 4.5}, {3.5, 4.5, 2.5, 6}, {2.5, 6, 1, 5.5}, {1, 5.5, 0, 5}},
	'T':  {{0, 0, 4, 0}, {2, 0, 2, 6}},
	'U':  {{0, 0, 0, 4.5}, {0, 4.5, 1, 6}, {1, 6, 3, 6}, {3, 6, 4, 4.5}, {4, 4.5, 4, 0}},
	'V':  {{0, 0, 2, 6}, {2, 6, 4, 0}},
	'W':  {{0, 0, 1, 6}, {1, 6, 2, 2.5}, {2, 2.5, 3, 6}, {3, 6, 4, 0}},
	'X':  {{0, 0, 4, 6}, {4, 0, 0, 6}},
	'Y':  {{0, 0, 2, 3}, {4, 0, 2, 3}, {2, 3, 2, 6}},
	'Z':  {{0, 0, 4, 0}, {4, 0, 0, 6}, {0, 6, 4, 6}},
	'0':  {{1, 0, 3, 0}, {3, 0, 4, 1.5}, {4, 1.5, 4, 4.5}, {4, 4.5, 3, 6}, {3, 6, 1, 6}, {1, 6, 0, 4.5}, {0, 4.5, 0, 1.5}, {0, 1.5, 1, 0}, {1, 5, 3, 1}},
	'1':  {{1, 1, 2.5, 0}, {2.5, 0, 2.5, 6}, {1, 6, 4, 6}},
	'2':  {{0.5, 1.5, 1.5, 0}, {1.5, 0, 3, 0.5}, {3, 0.5, 3.5, 2}, {3.5, 2, 0, 6}, {0, 6, 4, 6}},
	'3':  {{0.5, 0.5, 3, 0}, {3, 0, 3.5, 1.5}, {3.5, 1.5, 2, 3}, {2, 3, 3.5, 3.2}, {3.5, 3.2, 3, 5.5}, {3, 5.5, 0.5, 6}},
	'4':  {{3, 6, 3, 0}, {3, 0, 0, 4}, {0, 4, 4, 4}},
	'5':  {{4, 0, 0.5, 0}, {0.5, 0, 0.5, 2.5}, {0.5, 2.5, 3, 2.5}, {3, 2.5, 3.5, 4.5}, {3.5, 4.5, 2.5, 6}, {2.5, 6, 0, 5.5}},
	'6':  {{3.5, 1, 2, 0}, {2, 0, 0.5, 2}, {0.5, 2, 0.5, 4.5}, {0.5, 4.5, 1.5, 6}, {1.5, 6, 3, 5.5}, {3, 5.5, 3.5, 4}, {3.5, 4, 2.5, 3}, {2.5, 3, 0.5, 3.5}},
	'7':  {{0, 0, 4, 0}, {4, 0, 1.5, 6}},
	'8':  {{1.5, 0, 2.5, 0}, {2.5, 0, 3.5, 1}, {3.5, 1, 2, 3}, {2, 3, 0.5, 1}, {0.5, 1, 1.5, 0}, {2, 3, 3.5, 4}, {3.5, 4, 3, 6}, {3, 6, 1, 6}, {1, 6, 0.5, 4}, {0.5, 4, 2, 3}},
	'9':  {{0.5, 5, 2, 6}, {2, 6, 3.5, 4}, {3.5, 4, 3.5, 1.5}, {3.5, 1.5, 2.5, 0}, {2.5, 0, 1, 0.5}, {1, 0.5, 0.5, 2}, {0.5, 2, 1.5, 3}, {1.5, 3, 3.5, 2.5}},
	'-':  {{0.5, 3, 3.5, 3}},
	'.':  {{1.8, 5.8, 2.2, 5.8}},
	'\'': {{2, 0, 1.8, 1.5}},
	'+':  {{2, 1, 2, 5}, {0, 3, 4, 3}},
}

// NameImagePNG naam wali photo (PNG) banata hai. Naam ke akshar
// bade (uppercase) honge; jo akshar nahi banta wo chhoot jayega.
// Ek bhi akshar na bane to phone number dikhega.
func NameImagePNG(name, phone string) ([]byte, error) {
	text := nameImageText(name)
	if text == "" {
		text = nameImageText(phone)
	}
	if text == "" {
		text = "WAPIX"
	}
	// Do panktiyon me baanto agar lamba hai (shabd par).
	lines := wrapNameLines(text, 14)
	const W, H = 1080, 1080
	img := image.NewRGBA(image.Rect(0, 0, W, H))
	bg := color.RGBA{0x0B, 0x53, 0x94, 0xFF}
	accent := color.RGBA{0x25, 0xD3, 0x66, 0xFF}
	fg := color.RGBA{0xFF, 0xFF, 0xFF, 0xFF}
	for y := 0; y < H; y++ {
		for x := 0; x < W; x++ {
			img.Set(x, y, bg)
		}
	}
	// Upar-neeche hari patti.
	for y := 0; y < 28; y++ {
		for x := 0; x < W; x++ {
			img.Set(x, y, accent)
			img.Set(x, H-1-y, accent)
		}
	}
	maxLen := 1
	for _, l := range lines {
		if len([]rune(l)) > maxLen {
			maxLen = len([]rune(l))
		}
	}
	// Akshar aakar: chaudaai me fit ho, unchaai seema me rahe.
	unit := float64(W-160) / (float64(maxLen)*5.2 - 1.2)
	if maxUnit := float64(H-320) / (float64(len(lines)) * 8.2); unit > maxUnit {
		unit = maxUnit
	}
	if unit < 6 {
		unit = 6
	}
	thick := unit * 0.55
	if thick < 3 {
		thick = 3
	}
	totalH := float64(len(lines))*8.2*unit - 2.2*unit
	startY := (float64(H) - totalH) / 2
	for li, line := range lines {
		runes := []rune(line)
		lineW := (float64(len(runes))*5.2 - 1.2) * unit
		startX := (float64(W) - lineW) / 2
		y0 := startY + float64(li)*8.2*unit
		for ci, r := range runes {
			if r == ' ' {
				continue
			}
			x0 := startX + float64(ci)*5.2*unit
			for _, st := range glyphs[r] {
				drawThickLine(img,
					x0+st.x1*unit, y0+st.y1*unit,
					x0+st.x2*unit, y0+st.y2*unit, thick, fg)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, fmt.Errorf("batch: naam photo nahi bani: %w", err)
	}
	return buf.Bytes(), nil
}

// nameImageText naam ko bade aksharon me badalta hai, sirf wahi
// akshar rakhta hai jo bante hain.
func nameImageText(name string) string {
	var b strings.Builder
	lastSpace := true
	for _, r := range strings.ToUpper(strings.TrimSpace(name)) {
		if r == ' ' || r == '\t' {
			if !lastSpace {
				b.WriteRune(' ')
				lastSpace = true
			}
			continue
		}
		if _, ok := glyphs[r]; ok {
			b.WriteRune(r)
			lastSpace = false
		}
	}
	return strings.TrimSpace(b.String())
}

func wrapNameLines(text string, maxRunes int) []string {
	words := strings.Fields(text)
	if len(words) == 0 {
		return []string{text}
	}
	lines := []string{}
	cur := ""
	for _, w := range words {
		if len([]rune(w)) > maxRunes {
			w = string([]rune(w)[:maxRunes])
		}
		switch {
		case cur == "":
			cur = w
		case len([]rune(cur))+1+len([]rune(w)) <= maxRunes:
			cur += " " + w
		default:
			lines = append(lines, cur)
			cur = w
		}
		if len(lines) == 2 {
			break
		}
	}
	if cur != "" && len(lines) < 3 {
		lines = append(lines, cur)
	}
	if len(lines) > 3 {
		lines = lines[:3]
	}
	return lines
}

// drawThickLine moti rekha kheenchta hai (bindu-dar-bindu gole).
func drawThickLine(img *image.RGBA, x1, y1, x2, y2, thick float64, c color.Color) {
	dx, dy := x2-x1, y2-y1
	dist := dx*dx + dy*dy
	steps := int(dist)
	if steps < 1 {
		steps = 1
	}
	// Kadam lagbhag 1 pixel ka ho.
	steps = int(math.Sqrt(dist)) + 1
	r := thick / 2
	bounds := img.Bounds()
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		cx, cy := x1+dx*t, y1+dy*t
		for oy := -r; oy <= r; oy++ {
			for ox := -r; ox <= r; ox++ {
				if ox*ox+oy*oy > r*r {
					continue
				}
				px, py := int(cx+ox), int(cy+oy)
				if px >= bounds.Min.X && px < bounds.Max.X &&
					py >= bounds.Min.Y && py < bounds.Max.Y {
					img.Set(px, py, c)
				}
			}
		}
	}
}
