package dvm

import (
	"bytes"
	"image"
	"image/draw"
)

// Bitmap is the payload of an android.graphics.Bitmap: RGBA_8888 with
// premultiplied alpha, Android's default. Native code changes Pixels through
// AndroidBitmap_lockPixels.
type Bitmap struct {
	Width, Height int
	Pixels        []byte // Width*Height*4
}

func (*Bitmap) javaKind() string { return "Bitmap" }
func (b *Bitmap) cloneWith(cloner) any {
	return &Bitmap{b.Width, b.Height, bytes.Clone(b.Pixels)}
}

// Image is the bitmap as a Go image, sharing its pixels.
func (b *Bitmap) Image() *image.RGBA {
	return &image.RGBA{Pix: b.Pixels, Stride: b.Width * 4, Rect: image.Rect(0, 0, b.Width, b.Height)}
}

// NewBitmap makes an android.graphics.Bitmap from an image.
func NewBitmap(vm *VM, img image.Image) *Object {
	size := img.Bounds().Size()
	b := &Bitmap{size.X, size.Y, make([]byte, size.X*size.Y*4)}
	draw.Draw(b.Image(), b.Image().Rect, img, img.Bounds().Min, draw.Src)
	return vm.object("android/graphics/Bitmap", b)
}

func init() {
	bmp := func(c *call) *Bitmap { return c.recv.Value.(*Bitmap) }
	define("Bitmap", map[string]javaFunc{
		"getWidth()I":     func(c *call) any { return int32(bmp(c).Width) },
		"getHeight()I":    func(c *call) any { return int32(bmp(c).Height) },
		"getRowBytes()I":  func(c *call) any { return int32(bmp(c).Width * 4) },
		"getByteCount()I": func(c *call) any { return int32(len(bmp(c).Pixels)) },
		"isRecycled()Z":   func(*call) any { return false },
	})
}
