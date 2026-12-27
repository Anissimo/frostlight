package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
)

const iconSize = 32

// distance от точки до отрезка
func distance(px, py, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	t := math.Max(0, math.Min(1, ((px-ax)*dx+(py-ay)*dy)/(dx*dx+dy*dy)))
	return math.Hypot(px-ax-t*dx, py-ay-t*dy)
}

// snowflake рисует снежинку: белую для тёмной панели, чёрную для светлой
func snowflake(white bool) *image.NRGBA {
	var lines [][4]float64
	const center = iconSize / 2.0
	for arm := range 6 {
		angle := float64(arm)*math.Pi/3 - math.Pi/2
		point := func(x, y, direction, length float64) (float64, float64) {
			return x + length*math.Cos(direction), y + length*math.Sin(direction)
		}
		endX, endY := point(center, center, angle, 14.5)
		lines = append(lines, [4]float64{center, center, endX, endY})
		midX, midY := point(center, center, angle, 8.5)
		for _, side := range []float64{-1, 1} {
			x, y := point(midX, midY, angle+side*math.Pi/4, 5)
			lines = append(lines, [4]float64{midX, midY, x, y})
		}
	}
	shade := uint8(0)
	if white {
		shade = 255
	}
	canvas := image.NewNRGBA(image.Rect(0, 0, iconSize, iconSize))
	for y := range iconSize {
		for x := range iconSize {
			nearest := math.MaxFloat64
			for _, line := range lines {
				nearest = math.Min(nearest, distance(float64(x)+0.5, float64(y)+0.5, line[0], line[1], line[2], line[3]))
			}
			alpha := math.Max(0, math.Min(1, 1.9-nearest))
			canvas.SetNRGBA(x, y, color.NRGBA{shade, shade, shade, uint8(alpha * 255)})
		}
	}
	return canvas
}

func pngBytes(picture image.Image) []byte {
	var buffer bytes.Buffer
	_ = png.Encode(&buffer, picture)
	return buffer.Bytes()
}

// ico собирает классический ICO с BMP внутри, его понимает любой Windows
func ico(picture *image.NRGBA) []byte {
	var pixels bytes.Buffer
	for y := iconSize - 1; y >= 0; y-- {
		for x := range iconSize {
			c := picture.NRGBAAt(x, y)
			pixels.Write([]byte{c.B, c.G, c.R, c.A})
		}
	}
	pixels.Write(make([]byte, iconSize*4)) // пустая маска, прозрачность уже в альфе
	var buffer bytes.Buffer
	_ = binary.Write(&buffer, binary.LittleEndian, []any{
		uint16(0), uint16(1), uint16(1),
		uint8(iconSize), uint8(iconSize), uint8(0), uint8(0), uint16(1), uint16(32),
		uint32(40 + pixels.Len()), uint32(22),
		uint32(40), int32(iconSize), int32(iconSize * 2), uint16(1), uint16(32), [6]uint32{},
	})
	buffer.Write(pixels.Bytes())
	return buffer.Bytes()
}
