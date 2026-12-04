//go:build ignore

// gen_icons.go generates LocalBridge transparent PNG, multi-size ICO, web
// favicons, and Windows COFF .syso icon resource objects (amd64, arm64, 386)
// using only the Go standard library.
//
// Usage:
//
//	go run scripts/gen_icons.go
//	go run scripts/gen_icons.go -extract path/to/concept2.jpg
package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

const (
	masterPNGPath  = "assets/icons/localbridge-512.png"
	masterICOPath  = "assets/icons/localbridge.ico"
	uiLogoPNGPath  = "web/src/assets/logo.png"
	faviconPNGPath = "web/public/favicon.png"
	faviconICOPath = "web/public/favicon.ico"
)

var icoSizes = []int{16, 24, 32, 48, 64, 128, 256}

type coffTarget struct {
	path      string
	machine   uint16
	relocType uint16
}

var coffTargets = []coffTarget{
	{path: "cmd/localbridge/rsrc_windows_amd64.syso", machine: 0x8664, relocType: 0x0003},
	{path: "cmd/localbridge/rsrc_windows_arm64.syso", machine: 0xAA64, relocType: 0x0002},
	{path: "cmd/localbridge/rsrc_windows_386.syso", machine: 0x014c, relocType: 0x0007},
}

func main() {
	extractSrc := flag.String("extract", "", "optional source Concept 2 JPEG/PNG to extract transparent 512x512 master PNG from")
	previewOut := flag.String("preview", "", "optional path to write a light/dark transparency verification sheet PNG")
	flag.Parse()

	var master *image.NRGBA
	var err error
	if *extractSrc != "" {
		master, err = extractMasterFromConcept(*extractSrc)
		if err != nil {
			fatal("extract master PNG: %v", err)
		}
		if err := writePNG(masterPNGPath, master); err != nil {
			fatal("write %s: %v", masterPNGPath, err)
		}
		fmt.Printf("Extracted %s (%dx%d)\n", masterPNGPath, master.Bounds().Dx(), master.Bounds().Dy())
	} else {
		master, err = loadPNGAsNRGBA(masterPNGPath)
		if err != nil {
			fatal("load %s: %v", masterPNGPath, err)
		}
	}

	// Generate UI sidebar logo (128x128 for crisp HiDPI at 36-40px CSS size)
	uiLogo := resizeLanczos3(master, 128, 128)
	if err := writePNG(uiLogoPNGPath, uiLogo); err != nil {
		fatal("write %s: %v", uiLogoPNGPath, err)
	}

	// Generate browser favicon PNG (64x64)
	faviconPNG := resizeLanczos3(master, 64, 64)
	if err := writePNG(faviconPNGPath, faviconPNG); err != nil {
		fatal("write %s: %v", faviconPNGPath, err)
	}

	// Generate all ICO frames
	frames := make([]icoFrame, 0, len(icoSizes))
	for _, sz := range icoSizes {
		resized := resizeLanczos3(master, sz, sz)
		var payload []byte
		if sz >= 256 {
			var buf bytes.Buffer
			if err := png.Encode(&buf, resized); err != nil {
				fatal("encode PNG frame %d: %v", sz, err)
			}
			payload = buf.Bytes()
		} else {
			payload = encodeDIBFrame(resized)
		}
		frames = append(frames, icoFrame{
			width:  sz,
			height: sz,
			data:   payload,
		})
	}

	icoBytes := encodeICO(frames)
	if err := writeFile(masterICOPath, icoBytes); err != nil {
		fatal("write %s: %v", masterICOPath, err)
	}
	if err := writeFile(faviconICOPath, icoBytes); err != nil {
		fatal("write %s: %v", faviconICOPath, err)
	}

	for _, target := range coffTargets {
		sysoBytes := encodeIconSYSO(frames, target.machine, target.relocType)
		if err := writeFile(target.path, sysoBytes); err != nil {
			fatal("write %s: %v", target.path, err)
		}
		fmt.Printf("Generated %s (%d bytes)\n", target.path, len(sysoBytes))
	}

	if *previewOut != "" {
		sheet := buildPreviewSheet(master)
		if err := writePNG(*previewOut, sheet); err != nil {
			fatal("write preview %s: %v", *previewOut, err)
		}
		fmt.Printf("Wrote preview %s\n", *previewOut)
	}

	fmt.Printf("Generated icons: %s, %s, %s, %s, %s\n", masterPNGPath, masterICOPath, uiLogoPNGPath, faviconPNGPath, faviconICOPath)
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}

// extractMasterFromConcept cuts out the centered Clear Glass squircle icon from
// the approved 1024x1024 Concept 2 image using a sub-pixel anti-aliased signed
// distance field matching the measured outer glass rim, crops with balanced
// icon padding, and Lanczos3-downsamples to 512x512.
func extractMasterFromConcept(srcPath string) (*image.NRGBA, error) {
	f, err := os.Open(srcPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var src image.Image
	ext := filepath.Ext(srcPath)
	if ext == ".png" || ext == ".PNG" {
		src, err = png.Decode(f)
	} else {
		src, err = jpeg.Decode(f)
	}
	if err != nil {
		return nil, err
	}

	b := src.Bounds()
	w := b.Dx()
	scale := float64(w) / 1024.0
	cx := float64(b.Min.X) + 511.5*scale
	cy := float64(b.Min.Y) + 511.5*scale
	halfSize := 314.0 * scale
	cornerRadius := 151.0 * scale
	feather := 1.4 * scale

	// Tight square crop around the squircle with ~2.5% breathing margin
	cropHalf := int(math.Round(330.0 * scale))
	cropSize := cropHalf * 2
	x0 := int(math.Round(cx)) - cropHalf
	y0 := int(math.Round(cy)) - cropHalf

	cutout := image.NewNRGBA(image.Rect(0, 0, cropSize, cropSize))
	for y := 0; y < cropSize; y++ {
		sy := y0 + y
		for x := 0; x < cropSize; x++ {
			sx := x0 + x
			if sx < b.Min.X || sx >= b.Max.X || sy < b.Min.Y || sy >= b.Max.Y {
				continue
			}
			// Signed distance to rounded rectangle (negative inside, positive outside)
			px := math.Abs(float64(sx)-cx) - (halfSize - cornerRadius)
			py := math.Abs(float64(sy)-cy) - (halfSize - cornerRadius)
			qx := math.Max(px, 0)
			qy := math.Max(py, 0)
			sdf := math.Hypot(qx, qy) + math.Min(math.Max(px, py), 0) - cornerRadius

			if sdf >= feather {
				continue
			}
			var alpha float64
			if sdf <= -feather {
				alpha = 1.0
			} else {
				// Smoothstep transition across [-feather, +feather]
				t := (feather - sdf) / (2.0 * feather)
				alpha = t * t * (3.0 - 2.0*t)
			}

			r16, g16, b16, _ := src.At(sx, sy).RGBA()
			r := uint8(r16 >> 8)
			g := uint8(g16 >> 8)
			bl := uint8(b16 >> 8)
			a := uint8(math.Round(alpha * 255.0))
			cutout.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: bl, A: a})
		}
	}

	return resizeLanczos3(cutout, 512, 512), nil
}

func loadPNGAsNRGBA(path string) (*image.NRGBA, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			dst.Set(x-b.Min.X, y-b.Min.Y, color.NRGBAModel.Convert(img.At(x, y)))
		}
	}
	return dst, nil
}

func writePNG(path string, img image.Image) error {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, img); err != nil {
		return err
	}
	return writeFile(path, buf.Bytes())
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// resizeLanczos3 resamples NRGBA images in premultiplied alpha space using a
// separable Lanczos-3 kernel so transparent edges stay crisp with zero fringing.
func resizeLanczos3(src *image.NRGBA, dstW, dstH int) *image.NRGBA {
	srcW := src.Bounds().Dx()
	srcH := src.Bounds().Dy()
	if srcW == dstW && srcH == dstH {
		out := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
		copy(out.Pix, src.Pix)
		return out
	}

	// Convert to premultiplied float64 buffer
	tmp := make([]float64, dstW*srcH*4)
	scaleX := float64(srcW) / float64(dstW)
	supportX := 3.0 * math.Max(1.0, scaleX)
	invFilterScaleX := 1.0 / math.Max(1.0, scaleX)

	for x := 0; x < dstW; x++ {
		center := (float64(x)+0.5)*scaleX - 0.5
		left := int(math.Floor(center - supportX))
		right := int(math.Ceil(center + supportX))
		if left < 0 {
			left = 0
		}
		if right >= srcW {
			right = srcW - 1
		}
		weights := make([]float64, right-left+1)
		wsum := 0.0
		for sx := left; sx <= right; sx++ {
			w := lanczos3((float64(sx) - center) * invFilterScaleX)
			weights[sx-left] = w
			wsum += w
		}
		for y := 0; y < srcH; y++ {
			var pr, pg, pb, pa float64
			for sx := left; sx <= right; sx++ {
				w := weights[sx-left] / wsum
				off := src.PixOffset(sx, y)
				a := float64(src.Pix[off+3]) / 255.0
				pr += float64(src.Pix[off+0]) * a * w
				pg += float64(src.Pix[off+1]) * a * w
				pb += float64(src.Pix[off+2]) * a * w
				pa += a * w
			}
			di := (y*dstW + x) * 4
			tmp[di+0] = pr
			tmp[di+1] = pg
			tmp[di+2] = pb
			tmp[di+3] = pa
		}
	}

	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	scaleY := float64(srcH) / float64(dstH)
	supportY := 3.0 * math.Max(1.0, scaleY)
	invFilterScaleY := 1.0 / math.Max(1.0, scaleY)

	for y := 0; y < dstH; y++ {
		center := (float64(y)+0.5)*scaleY - 0.5
		top := int(math.Floor(center - supportY))
		bottom := int(math.Ceil(center + supportY))
		if top < 0 {
			top = 0
		}
		if bottom >= srcH {
			bottom = srcH - 1
		}
		weights := make([]float64, bottom-top+1)
		wsum := 0.0
		for sy := top; sy <= bottom; sy++ {
			w := lanczos3((float64(sy) - center) * invFilterScaleY)
			weights[sy-top] = w
			wsum += w
		}
		for x := 0; x < dstW; x++ {
			var pr, pg, pb, pa float64
			for sy := top; sy <= bottom; sy++ {
				w := weights[sy-top] / wsum
				si := (sy*dstW + x) * 4
				pr += tmp[si+0] * w
				pg += tmp[si+1] * w
				pb += tmp[si+2] * w
				pa += tmp[si+3] * w
			}
			pa = clamp01(pa)
			var r, g, b float64
			if pa > 1e-6 {
				r = pr / pa
				g = pg / pa
				b = pb / pa
			}
			off := dst.PixOffset(x, y)
			dst.Pix[off+0] = clampByte(r)
			dst.Pix[off+1] = clampByte(g)
			dst.Pix[off+2] = clampByte(b)
			dst.Pix[off+3] = clampByte(pa * 255.0)
		}
	}
	return dst
}

func lanczos3(x float64) float64 {
	if x == 0 {
		return 1.0
	}
	ax := math.Abs(x)
	if ax >= 3.0 {
		return 0.0
	}
	pix := math.Pi * ax
	return (math.Sin(pix) / pix) * (math.Sin(pix/3.0) / (pix / 3.0))
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}

// encodeDIBFrame encodes an NRGBA image as a Windows 32-bit BGRA BITMAPINFOHEADER
// icon payload with a 1-bit AND mask.
func encodeDIBFrame(img *image.NRGBA) []byte {
	w := img.Bounds().Dx()
	h := img.Bounds().Dy()
	andStride := ((w + 31) / 32) * 4
	xorSize := w * h * 4
	andSize := andStride * h

	buf := bytes.NewBuffer(make([]byte, 0, 40+xorSize+andSize))
	// BITMAPINFOHEADER (40 bytes)
	_ = binary.Write(buf, binary.LittleEndian, uint32(40))              // biSize
	_ = binary.Write(buf, binary.LittleEndian, int32(w))                // biWidth
	_ = binary.Write(buf, binary.LittleEndian, int32(h*2))              // biHeight (XOR + AND)
	_ = binary.Write(buf, binary.LittleEndian, uint16(1))               // biPlanes
	_ = binary.Write(buf, binary.LittleEndian, uint16(32))              // biBitCount
	_ = binary.Write(buf, binary.LittleEndian, uint32(0))               // biCompression = BI_RGB
	_ = binary.Write(buf, binary.LittleEndian, uint32(xorSize+andSize)) // biSizeImage
	_ = binary.Write(buf, binary.LittleEndian, int32(0))                // biXPelsPerMeter
	_ = binary.Write(buf, binary.LittleEndian, int32(0))                // biYPelsPerMeter
	_ = binary.Write(buf, binary.LittleEndian, uint32(0))               // biClrUsed
	_ = binary.Write(buf, binary.LittleEndian, uint32(0))               // biClrImportant

	// XOR bitmap: bottom-up BGRA
	for y := h - 1; y >= 0; y-- {
		for x := 0; x < w; x++ {
			off := img.PixOffset(x, y)
			buf.WriteByte(img.Pix[off+2]) // B
			buf.WriteByte(img.Pix[off+1]) // G
			buf.WriteByte(img.Pix[off+0]) // R
			buf.WriteByte(img.Pix[off+3]) // A
		}
	}

	// AND mask: bottom-up 1-bit per pixel (1 = transparent)
	row := make([]byte, andStride)
	for y := h - 1; y >= 0; y-- {
		clear(row)
		for x := 0; x < w; x++ {
			off := img.PixOffset(x, y)
			if img.Pix[off+3] < 128 {
				row[x/8] |= 1 << (7 - uint(x%8))
			}
		}
		buf.Write(row)
	}
	return buf.Bytes()
}

type icoFrame struct {
	width  int
	height int
	data   []byte
}

func icoDimByte(v int) byte {
	if v >= 256 {
		return 0
	}
	return byte(v)
}

func encodeICO(frames []icoFrame) []byte {
	var buf bytes.Buffer
	// ICONDIR (6 bytes)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(frames)))

	offset := uint32(6 + 16*len(frames))
	for _, fr := range frames {
		buf.WriteByte(icoDimByte(fr.width))
		buf.WriteByte(icoDimByte(fr.height))
		buf.WriteByte(0) // color count
		buf.WriteByte(0) // reserved
		_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
		_ = binary.Write(&buf, binary.LittleEndian, uint16(32))
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(fr.data)))
		_ = binary.Write(&buf, binary.LittleEndian, offset)
		offset += uint32(len(fr.data))
	}
	for _, fr := range frames {
		buf.Write(fr.data)
	}
	return buf.Bytes()
}

// encodeIconSYSO builds a minimal valid Windows COFF object file (.syso)
// containing a .rsrc section with RT_ICON (IDs 1..N) and RT_GROUP_ICON (ID 1)
// so `go build` embeds the application icon natively with CGO_ENABLED=0.
func encodeIconSYSO(frames []icoFrame, machine, relocType uint16) []byte {
	// Build GRPICONDIR payload for RT_GROUP_ICON ID 1
	var grp bytes.Buffer
	_ = binary.Write(&grp, binary.LittleEndian, uint16(0))
	_ = binary.Write(&grp, binary.LittleEndian, uint16(1))
	_ = binary.Write(&grp, binary.LittleEndian, uint16(len(frames)))
	for i, fr := range frames {
		grp.WriteByte(icoDimByte(fr.width))
		grp.WriteByte(icoDimByte(fr.height))
		grp.WriteByte(0) // color count
		grp.WriteByte(0) // reserved
		_ = binary.Write(&grp, binary.LittleEndian, uint16(1))
		_ = binary.Write(&grp, binary.LittleEndian, uint16(32))
		_ = binary.Write(&grp, binary.LittleEndian, uint32(len(fr.data)))
		_ = binary.Write(&grp, binary.LittleEndian, uint16(i+1)) // RT_ICON resource ID
	}
	grpBytes := grp.Bytes()

	// Layout of .rsrc section:
	// 1. Root directory (2 entries: RT_ICON=3, RT_GROUP_ICON=14)
	// 2. RT_ICON ID directory (N entries: 1..N)
	// 3. RT_GROUP_ICON ID directory (1 entry: 1)
	// 4. Language directories (N for RT_ICON + 1 for RT_GROUP_ICON, each 1 entry: 0x0409)
	// 5. Data entries (N for RT_ICON + 1 for RT_GROUP_ICON, 16 bytes each)
	// 6. Data payloads (aligned to 4 bytes)
	n := len(frames)
	dirSize := func(entries int) uint32 { return uint32(16 + 8*entries) }

	offRoot := uint32(0)
	offIconIDDir := offRoot + dirSize(2)
	offGroupIDDir := offIconIDDir + dirSize(n)
	offIconLangDirs := offGroupIDDir + dirSize(1)
	offGroupLangDir := offIconLangDirs + uint32(n)*dirSize(1)
	offIconDataEntries := offGroupLangDir + dirSize(1)
	offGroupDataEntry := offIconDataEntries + uint32(n)*16
	offPayloads := offGroupDataEntry + 16

	align4 := func(v uint32) uint32 { return (v + 3) &^ 3 }
	iconDataOffsets := make([]uint32, n)
	cursor := align4(offPayloads)
	for i, fr := range frames {
		iconDataOffsets[i] = cursor
		cursor = align4(cursor + uint32(len(fr.data)))
	}
	groupDataOffset := cursor
	totalRsrcSize := align4(groupDataOffset + uint32(len(grpBytes)))

	rsrc := make([]byte, totalRsrcSize)
	putU16 := func(off uint32, v uint16) { binary.LittleEndian.PutUint16(rsrc[off:], v) }
	putU32 := func(off uint32, v uint32) { binary.LittleEndian.PutUint32(rsrc[off:], v) }

	const dirFlag = uint32(0x80000000)
	const rtIcon = uint32(3)
	const rtGroupIcon = uint32(14)
	const langEnUS = uint32(0x0409)

	// Root dir
	putU16(offRoot+14, 2)
	putU32(offRoot+16, rtIcon)
	putU32(offRoot+20, dirFlag|offIconIDDir)
	putU32(offRoot+24, rtGroupIcon)
	putU32(offRoot+28, dirFlag|offGroupIDDir)

	// RT_ICON ID dir
	putU16(offIconIDDir+14, uint16(n))
	for i := 0; i < n; i++ {
		e := offIconIDDir + 16 + uint32(i)*8
		putU32(e, uint32(i+1))
		putU32(e+4, dirFlag|(offIconLangDirs+uint32(i)*dirSize(1)))
	}

	// RT_GROUP_ICON ID dir
	putU16(offGroupIDDir+14, 1)
	putU32(offGroupIDDir+16, 1)
	putU32(offGroupIDDir+20, dirFlag|offGroupLangDir)

	// RT_ICON Language dirs + Data entries
	type reloc struct {
		vaddr uint32
	}
	relocs := make([]reloc, 0, n+1)
	for i, fr := range frames {
		ld := offIconLangDirs + uint32(i)*dirSize(1)
		de := offIconDataEntries + uint32(i)*16
		putU16(ld+14, 1)
		putU32(ld+16, langEnUS)
		putU32(ld+20, de)

		putU32(de+0, iconDataOffsets[i])
		putU32(de+4, uint32(len(fr.data)))
		relocs = append(relocs, reloc{vaddr: de})
		copy(rsrc[iconDataOffsets[i]:], fr.data)
	}

	// RT_GROUP_ICON Language dir + Data entry
	putU16(offGroupLangDir+14, 1)
	putU32(offGroupLangDir+16, langEnUS)
	putU32(offGroupLangDir+20, offGroupDataEntry)

	putU32(offGroupDataEntry+0, groupDataOffset)
	putU32(offGroupDataEntry+4, uint32(len(grpBytes)))
	relocs = append(relocs, reloc{vaddr: offGroupDataEntry})
	copy(rsrc[groupDataOffset:], grpBytes)

	// Assemble COFF object:
	// File header (20) + 1 Section header (40) + RawData + Relocations (10*len) + 1 Symbol (18) + StringTable (4)
	const fileHdrSize = 20
	const sectHdrSize = 40
	ptrRawData := uint32(fileHdrSize + sectHdrSize)
	ptrRelocs := ptrRawData + totalRsrcSize
	ptrSymbols := ptrRelocs + uint32(len(relocs)*10)

	var out bytes.Buffer
	// COFF File Header (20 bytes)
	_ = binary.Write(&out, binary.LittleEndian, machine)
	_ = binary.Write(&out, binary.LittleEndian, uint16(1)) // NumberOfSections
	_ = binary.Write(&out, binary.LittleEndian, uint32(0)) // TimeDateStamp (deterministic)
	_ = binary.Write(&out, binary.LittleEndian, ptrSymbols)
	_ = binary.Write(&out, binary.LittleEndian, uint32(1)) // NumberOfSymbols
	_ = binary.Write(&out, binary.LittleEndian, uint16(0)) // SizeOfOptionalHeader
	_ = binary.Write(&out, binary.LittleEndian, uint16(0)) // Characteristics

	// Section Header: .rsrc (40 bytes)
	out.Write([]byte(".rsrc\x00\x00\x00"))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0)) // VirtualSize
	_ = binary.Write(&out, binary.LittleEndian, uint32(0)) // VirtualAddress
	_ = binary.Write(&out, binary.LittleEndian, totalRsrcSize)
	_ = binary.Write(&out, binary.LittleEndian, ptrRawData)
	_ = binary.Write(&out, binary.LittleEndian, ptrRelocs)
	_ = binary.Write(&out, binary.LittleEndian, uint32(0)) // PointerToLinenumbers
	_ = binary.Write(&out, binary.LittleEndian, uint16(len(relocs)))
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))          // NumberOfLinenumbers
	_ = binary.Write(&out, binary.LittleEndian, uint32(0x40000040)) // INITIALIZED_DATA | MEM_READ

	// Section raw data
	out.Write(rsrc)

	// COFF Relocations (10 bytes each)
	for _, r := range relocs {
		_ = binary.Write(&out, binary.LittleEndian, r.vaddr)
		_ = binary.Write(&out, binary.LittleEndian, uint32(0)) // SymbolTableIndex (.rsrc)
		_ = binary.Write(&out, binary.LittleEndian, relocType)
	}

	// Symbol table: 1 static section symbol for .rsrc (18 bytes)
	out.Write([]byte(".rsrc\x00\x00\x00"))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0)) // Value
	_ = binary.Write(&out, binary.LittleEndian, int16(1))  // SectionNumber (1-based)
	_ = binary.Write(&out, binary.LittleEndian, uint16(0)) // Type
	out.WriteByte(3)                                       // StorageClass = IMAGE_SYM_CLASS_STATIC
	out.WriteByte(0)                                       // NumberOfAuxSymbols

	// Empty string table (4-byte length = 4)
	_ = binary.Write(&out, binary.LittleEndian, uint32(4))

	return out.Bytes()
}

// buildPreviewSheet composites the icon over light (#f5f5f7) and dark (#141416)
// surfaces at multiple sizes to visually verify clean transparency edges.
func buildPreviewSheet(master *image.NRGBA) *image.NRGBA {
	const sheetW, sheetH = 640, 320
	sheet := image.NewNRGBA(image.Rect(0, 0, sheetW, sheetH))
	lightBG := color.NRGBA{R: 0xf5, G: 0xf5, B: 0xf7, A: 0xff}
	darkBG := color.NRGBA{R: 0x14, G: 0x14, B: 0x16, A: 0xff}
	for y := 0; y < sheetH; y++ {
		for x := 0; x < sheetW; x++ {
			if x < sheetW/2 {
				sheet.SetNRGBA(x, y, lightBG)
			} else {
				sheet.SetNRGBA(x, y, darkBG)
			}
		}
	}
	drawOver := func(dst *image.NRGBA, src *image.NRGBA, dx, dy int) {
		sb := src.Bounds()
		for y := 0; y < sb.Dy(); y++ {
			for x := 0; x < sb.Dx(); x++ {
				sp := src.NRGBAAt(x, y)
				if sp.A == 0 {
					continue
				}
				dp := dst.NRGBAAt(dx+x, dy+y)
				a := float64(sp.A) / 255.0
				ia := 1.0 - a
				dst.SetNRGBA(dx+x, dy+y, color.NRGBA{
					R: clampByte(float64(sp.R)*a + float64(dp.R)*ia),
					G: clampByte(float64(sp.G)*a + float64(dp.G)*ia),
					B: clampByte(float64(sp.B)*a + float64(dp.B)*ia),
					A: 255,
				})
			}
		}
	}
	s160 := resizeLanczos3(master, 160, 160)
	s48 := resizeLanczos3(master, 48, 48)
	s32 := resizeLanczos3(master, 32, 32)
	s16 := resizeLanczos3(master, 16, 16)
	for _, baseX := range []int{0, 320} {
		drawOver(sheet, s160, baseX+80, 32)
		drawOver(sheet, s48, baseX+64, 224)
		drawOver(sheet, s32, baseX+136, 232)
		drawOver(sheet, s16, baseX+192, 240)
	}
	return sheet
}
