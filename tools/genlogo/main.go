// genlogo 生成 Deploy Toolkit 应用图标（透明圆角渐变 + 白色堆叠图层标志）。
// 纯标准库 + golang.org/x/image 渲染，输出：
//   - internal/ui/appicon.png        512×512（嵌入程序，用作窗口/任务栏图标）
//   - build/ui-preview/logo-1024.png 1024×1024 高清母版
//   - build/ui-preview/logo-showcase.png 多尺寸/深浅任务栏预览图
//
// 用法：go run ./tools/genlogo
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"

	"golang.org/x/image/draw"
)

// 设计稿统一按 1024×1024 坐标描述。
const design = 1024.0

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func mix(a, b, t float64) float64 { return a + (b-a)*t }

func mixColor(c0, c1 [3]float64, t float64) [3]float64 {
	return [3]float64{mix(c0[0], c1[0], t), mix(c0[1], c1[1], t), mix(c0[2], c1[2], t)}
}

// sdRoundBox 圆角矩形有向距离（负值在内部）。
func sdRoundBox(x, y, hw, hh, r float64) float64 {
	dx, dy := math.Abs(x)-hw+r, math.Abs(y)-hh+r
	if dx < 0 {
		dx = 0
	}
	if dy < 0 {
		dy = 0
	}
	return math.Hypot(dx, dy) - r
}

// sdRhombus 菱形有向距离：半对角线 w/h，无圆角。
func sdRhombus(x, y, w, h float64) float64 {
	k := math.Hypot(1/w, 1/h) // 法向系数
	return (math.Abs(x)/w + math.Abs(y)/h - 1) / k
}

// sdRoundRhombus 圆角菱形：内缩菱形再外扩半径 r。
func sdRoundRhombus(x, y, w, h, r float64) float64 {
	d := 1 / math.Hypot(1/w, 1/h) // 原点到边的距离
	scale := 1 - r/d
	return sdRhombus(x, y, w*scale, h*scale) - r
}

// sdCapsule 胶囊线段（圆头圆角）。
func sdCapsule(x, y, ax, ay, bx, by, r float64) float64 {
	pax, pay := x-ax, y-ay
	bax, bay := bx-ax, by-ay
	h := clamp((pax*bax+pay*bay)/(bax*bax+bay*bay), 0, 1)
	return math.Hypot(pax-bax*h, pay-bay*h) - r
}

// renderMaster 在 1024×1024 设计空间按 scale 倍渲染为 RGBA（预乘 alpha）。
func renderMaster(scale int) *image.RGBA {
	n := int(design) * scale
	img := image.NewRGBA(image.Rect(0, 0, n, n))

	// 品牌渐变色标（蓝 → 靛 → 紫，与界面 BrandFrom/BrandTo 一致）
	c0 := [3]float64{0x4c, 0x8d, 0xff}
	c1 := [3]float64{0x62, 0x76, 0xff}
	c2 := [3]float64{0x88, 0x5c, 0xf6}
	darkViolet := [3]float64{0x2b, 0x1c, 0x7c}

	// 图标主体：外留 60px 透明边距，圆角 212。
	const (
		margin   = 60.0
		half     = (design - 2*margin) / 2 // 452
		radius   = 212.0
		cx, cy   = design / 2, design / 2
		glyphR   = 46.0
		diaCY    = 362.0
		diaW     = 252.0
		diaH     = 156.0
		diaR     = 34.0
		chevTopY = 470.0
		chevDX   = 224.0
		chevDrop = 136.0
		chevGap  = 160.0
	)

	for py := 0; py < n; py++ {
		for px := 0; px < n; px++ {
			// 2×2 子采样，提升边缘平滑度
			var rSum, gSum, bSum, aSum float64
			for sy := 0; sy < 2; sy++ {
				for sx := 0; sx < 2; sx++ {
					x := (float64(px) + 0.5 + float64(sx)*0.5 - 0.25) / float64(scale)
					y := (float64(py) + 0.5 + float64(sy)*0.5 - 0.25) / float64(scale)
					r, g, b, a := shade(x, y, float64(scale), c0, c1, c2, darkViolet,
						margin, half, radius, cx, cy, glyphR, diaCY, diaW, diaH, diaR,
						chevTopY, chevDX, chevDrop, chevGap)
					rSum += r * a
					gSum += g * a
					bSum += b * a
					aSum += a
				}
			}
			const inv = 1.0 / 4.0
			a := aSum * inv
			if a <= 0 {
				continue
			}
			// 子采样平均得到非预乘颜色，再乘回平均 alpha
			r := (rSum * inv) / a
			g := (gSum * inv) / a
			b := (bSum * inv) / a
			img.SetRGBA(px, py, color.RGBA{
				R: uint8(clamp(r+0.5, 0, 255)),
				G: uint8(clamp(g+0.5, 0, 255)),
				B: uint8(clamp(b+0.5, 0, 255)),
				A: uint8(clamp(a*255+0.5, 0, 255)),
			})
		}
	}
	return img
}

func shade(x, y, scale float64, c0, c1, c2, darkViolet [3]float64,
	margin, half, radius, cx, cy, glyphR, diaCY, diaW, diaH, diaR,
	chevTopY, chevDX, chevDrop, chevGap float64) (r, g, b, a float64) {

	// 1) 圆角方形主体
	dTile := sdRoundBox(x-cx, y-cy, half, half, radius)
	cov := clamp(0.5-dTile*scale, 0, 1)
	if cov <= 0 {
		return 0, 0, 0, 0
	}

	// 2) 线性渐变（左上 → 右下）
	t := clamp(((x-margin)+(y-margin))/(4*half), 0, 1)
	var col [3]float64
	if t < 0.55 {
		col = mixColor(c0, c1, t/0.55)
	} else {
		col = mixColor(c1, c2, (t-0.55)/0.45)
	}

	// 3) 左上柔光 + 顶部高光，右下压暗，营造轻微立体感
	hl := math.Hypot(x-330, y-250)
	glow := math.Pow(clamp(1-hl/620, 0, 1), 2) * 0.24
	topSheen := math.Pow(clamp(1-(y-margin)/(half*0.9), 0, 1), 1.6) * 0.10
	whiteMix := clamp(glow+topSheen, 0, 0.42)
	col = mixColor(col, [3]float64{255, 255, 255}, whiteMix)
	dk := math.Pow(clamp(((x-margin)+(y-margin)-1350)/650, 0, 1), 1.3) * 0.22
	col = mixColor(col, darkViolet, dk)

	// 4) 内侧 1px 高光描边（大尺寸时提升边缘质感）
	dRing := math.Abs(dTile+3.2) - 1.3
	ring := clamp(0.5-dRing*scale, 0, 1) * 0.16
	col = mixColor(col, [3]float64{255, 255, 255}, ring)

	// 5) 白色堆叠图层标志：圆角菱形 + 两道圆头折线
	dDia := sdRoundRhombus(x-cx, y-diaCY, diaW, diaH, diaR)
	dChev := math.Inf(1)
	for i := 0; i < 2; i++ {
		baseY := chevTopY + float64(i)*chevGap
		d1 := sdCapsule(x, y, cx-chevDX, baseY, cx, baseY+chevDrop, glyphR)
		d2 := sdCapsule(x, y, cx, baseY+chevDrop, cx+chevDX, baseY, glyphR)
		dChev = math.Min(dChev, math.Min(d1, d2))
	}
	dGlyph := math.Min(dDia, dChev)
	gcov := clamp(0.5-dGlyph*scale, 0, 1)
	col = mixColor(col, [3]float64{255, 255, 255}, gcov)

	return col[0], col[1], col[2], cov
}

// resize 使用 CatmullRom 缩放 RGBA 图像（预乘 alpha 安全）。
func resize(src *image.RGBA, w, h int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
	return dst
}

// down 逐级折半缩放，保证小尺寸依旧清晰锐利。
func down(src *image.RGBA, targets ...int) map[int]*image.RGBA {
	out := map[int]*image.RGBA{}
	cur := src
	for _, t := range targets {
		for cur.Bounds().Dx()/2 >= t {
			w := cur.Bounds().Dx() / 2
			cur = resize(cur, w, w)
		}
		if cur.Bounds().Dx() != t {
			cur = resize(cur, t, t)
		}
		out[t] = cur
	}
	return out
}

func writePNG(path string, img image.Image) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		panic(err)
	}
	f, err := os.Create(path)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		panic(err)
	}
	fmt.Println("wrote", path)
}

func fillRect(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	draw.Draw(img, image.Rect(x0, y0, x1, y1), &image.Uniform{c}, image.Point{}, draw.Over)
}

func fillRoundRect(img *image.RGBA, x, y, w, h, r int, c color.RGBA) {
	src := image.NewUniform(c)
	// 中间矩形 + 四角圆
	draw.Draw(img, image.Rect(x+r, y, x+w-r, y+h), src, image.Point{}, draw.Over)
	draw.Draw(img, image.Rect(x, y+r, x+w, y+h-r), src, image.Point{}, draw.Over)
	for _, q := range [][2]int{{x + r, y + r}, {x + w - r - 1, y + r}, {x + r, y + h - r - 1}, {x + w - r - 1, y + h - r - 1}} {
		cx, cy := q[0], q[1]
		for dy := -r; dy <= r; dy++ {
			for dx := -r; dx <= r; dx++ {
				if dx*dx+dy*dy <= r*r {
					img.SetRGBA(cx+dx, cy+dy, compositeOver(img.RGBAAt(cx+dx, cy+dy), c))
				}
			}
		}
	}
}

func compositeOver(dst, src color.RGBA) color.RGBA {
	// 仅用于不透明背景叠加不透明色
	return src
}

// showcase 生成深浅背景下的尺寸与任务栏预览图。
func showcase(sizes map[int]*image.RGBA) *image.RGBA {
	const W, H = 1280, 720
	img := image.NewRGBA(image.Rect(0, 0, W, H))
	fillRect(img, 0, 0, W/2, H, color.RGBA{0xf2, 0xf4, 0xf9, 255})
	fillRect(img, W/2, 0, W, H, color.RGBA{0x0b, 0x0e, 0x14, 255})

	drawIcon := func(icon *image.RGBA, x, y int) {
		r := image.Rect(x, y, x+icon.Bounds().Dx(), y+icon.Bounds().Dy())
		draw.Over.Draw(img, r, icon, icon.Bounds().Min)
	}

	type panel struct {
		x0     int
		bg     color.RGBA
		barBg  color.RGBA
		barBrd color.RGBA
	}
	panels := []panel{
		{0, color.RGBA{0xf2, 0xf4, 0xf9, 255}, color.RGBA{0xff, 0xff, 0xff, 255}, color.RGBA{0xd9, 0xe0, 0xec, 255}},
		{W / 2, color.RGBA{0x0b, 0x0e, 0x14, 255}, color.RGBA{0x13, 0x18, 0x22, 255}, color.RGBA{0x2a, 0x34, 0x48, 255}},
	}
	for _, p := range panels {
		// 大图
		big := sizes[320]
		drawIcon(big, p.x0+(W/2-320)/2, 48)
		// 任务栏模拟条（上方尺寸行 + 下方任务栏）
		bx, by, bw, bh := p.x0+60, 430, W/2-120, 64
		fillRoundRect(img, bx, by, bw, bh, 16, p.barBg)
		// 任务栏图标（24px）与占位条示意
		order := []int{16, 24, 32, 48, 64}
		x := bx + 36
		for _, s := range order {
			ic := sizes[s]
			cy := by + (bh-s)/2
			drawIcon(ic, x, cy)
			x += s + 34
		}
		// 底部浅色/深色卡片上的 16px 强调行
		y2 := 540
		x = bx + 36
		for _, s := range []int{16, 24, 32} {
			ic := sizes[s]
			drawIcon(ic, x, y2+(48-s)/2)
			x += s + 30
		}
	}
	return img
}

// icoBMP 把单个尺寸的图像编码为 32 位 BMP 图标帧（直通 alpha + AND 掩码）。
func icoBMP(src *image.RGBA) []byte {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	andRow := ((w + 31) / 32) * 4
	xorLen := w * h * 4
	andLen := andRow * h

	var buf bytes.Buffer
	le := func(v any) { _ = binary.Write(&buf, binary.LittleEndian, v) }
	// BITMAPINFOHEADER
	le(uint32(40))
	le(int32(w))
	le(int32(h * 2)) // XOR + AND 两段高度
	le(uint16(1))
	le(uint16(32))
	le(uint32(0)) // BI_RGB
	le(uint32(xorLen + andLen))
	le(int32(0))
	le(int32(0))
	le(uint32(0))
	le(uint32(0))

	// XOR 位图：自下而上，BGRA（非预乘）
	for y := h - 1; y >= 0; y-- {
		for x := 0; x < w; x++ {
			c := src.RGBAAt(x, y)
			a := c.A
			var r, g, b uint8
			if a > 0 {
				r = uint8(min(255, int(c.R)*255/int(a)))
				g = uint8(min(255, int(c.G)*255/int(a)))
				b = uint8(min(255, int(c.B)*255/int(a)))
			}
			buf.Write([]byte{b, g, r, a})
		}
	}
	// AND 掩码：全透明像素置 1，其余交给 alpha 通道
	mask := make([]byte, andRow)
	for y := h - 1; y >= 0; y-- {
		for i := range mask {
			mask[i] = 0
		}
		for x := 0; x < w; x++ {
			if src.RGBAAt(x, y).A == 0 {
				mask[x/8] |= 1 << (7 - uint(x%8))
			}
		}
		buf.Write(mask)
	}
	return buf.Bytes()
}

// encodeICO 生成多尺寸 Windows 图标文件（小尺寸用 BMP，256 用 PNG 压缩）。
func encodeICO(sizes map[int]*image.RGBA, order []int) []byte {
	type frame struct {
		size int
		data []byte
	}
	frames := make([]frame, 0, len(order))
	for _, s := range order {
		src := sizes[s]
		if s >= 256 {
			var b bytes.Buffer
			if err := png.Encode(&b, src); err != nil {
				panic(err)
			}
			frames = append(frames, frame{s, b.Bytes()})
		} else {
			frames = append(frames, frame{s, icoBMP(src)})
		}
	}

	var buf bytes.Buffer
	le := func(v any) { _ = binary.Write(&buf, binary.LittleEndian, v) }
	le(uint16(0)) // reserved
	le(uint16(1)) // type=icon
	le(uint16(len(frames)))
	offset := 6 + 16*len(frames)
	for _, f := range frames {
		dim := byte(f.size)
		if f.size >= 256 {
			dim = 0
		}
		buf.WriteByte(dim)
		buf.WriteByte(dim)
		buf.WriteByte(0)
		buf.WriteByte(0)
		le(uint16(1))
		le(uint16(32))
		le(uint32(len(f.data)))
		le(uint32(offset))
		offset += len(f.data)
	}
	for _, f := range frames {
		buf.Write(f.data)
	}
	return buf.Bytes()
}

func main() {
	hi := renderMaster(2) // 2048
	m1024 := resize(hi, 1024, 1024)
	sizes := down(hi, 512, 320, 256, 128, 64, 48, 40, 32, 24, 20, 16)

	writePNG("internal/ui/appicon.png", sizes[512])
	writePNG("build/ui-preview/logo-1024.png", m1024)
	writePNG("build/ui-preview/logo-showcase.png", showcase(sizes))

	// Windows 图标文件（用于 rsrc 嵌入 exe 资源：开始菜单 / 桌面 / 资源管理器）
	icoPath := "build/ui-preview/logo.ico"
	if err := os.WriteFile(icoPath, encodeICO(sizes, []int{16, 20, 24, 32, 40, 48, 64, 128, 256}), 0o644); err != nil {
		panic(err)
	}
	fmt.Println("wrote", icoPath)
}
