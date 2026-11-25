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
	"slices"
	"strconv"
	"strings"
)

func convertIcon(input, output, dimensions string) error {
	var sizes []int
	for _, value := range strings.Split(dimensions, ",") {
		size, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || size < 1 || size > 256 {
			return fmt.Errorf("icon size %q must be between 1 and 256", value)
		}
		sizes = append(sizes, size)
	}
	slices.Sort(sizes)
	sizes = slices.Compact(sizes)

	file, err := os.Open(input)
	if err != nil {
		return err
	}
	source, err := png.Decode(file)
	file.Close()
	if err != nil {
		return err
	}

	icon := make([]byte, 6+16*len(sizes))
	binary.LittleEndian.PutUint16(icon[2:], 1)
	binary.LittleEndian.PutUint16(icon[4:], uint16(len(sizes)))
	for index, size := range sizes {
		var encoded bytes.Buffer
		if err := png.Encode(&encoded, resizeIcon(source, size)); err != nil {
			return err
		}
		entry := icon[6+16*index:]
		// ICO stores a 256-pixel dimension as zero.
		entry[0] = byte(size)
		entry[1] = byte(size)
		binary.LittleEndian.PutUint16(entry[4:], 1)
		binary.LittleEndian.PutUint16(entry[6:], 32)
		binary.LittleEndian.PutUint32(entry[8:], uint32(encoded.Len()))
		binary.LittleEndian.PutUint32(entry[12:], uint32(len(icon)))
		icon = append(icon, encoded.Bytes()...)
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		return err
	}
	return os.WriteFile(output, icon, 0o644)
}

func resizeIcon(source image.Image, size int) *image.RGBA {
	bounds := source.Bounds()
	scale := float64(size) / float64(max(bounds.Dx(), bounds.Dy()))
	width := max(1, int(math.Round(float64(bounds.Dx())*scale)))
	height := max(1, int(math.Round(float64(bounds.Dy())*scale)))
	left, top := (size-width)/2, (size-height)/2
	result := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < height; y++ {
		y0, y1, fy := samplePosition(y, height, bounds.Min.Y, bounds.Dy())
		for x := 0; x < width; x++ {
			x0, x1, fx := samplePosition(x, width, bounds.Min.X, bounds.Dx())
			// RGBA samples are premultiplied, so transparent borders stay clean.
			r00, g00, b00, a00 := source.At(x0, y0).RGBA()
			r10, g10, b10, a10 := source.At(x1, y0).RGBA()
			r01, g01, b01, a01 := source.At(x0, y1).RGBA()
			r11, g11, b11, a11 := source.At(x1, y1).RGBA()
			result.SetRGBA64(left+x, top+y, color.RGBA64{
				R: interpolate(r00, r10, r01, r11, fx, fy),
				G: interpolate(g00, g10, g01, g11, fx, fy),
				B: interpolate(b00, b10, b01, b11, fx, fy),
				A: interpolate(a00, a10, a01, a11, fx, fy),
			})
		}
	}
	return result
}

func samplePosition(pixel, targetSize, sourceStart, sourceSize int) (int, int, float64) {
	position := (float64(pixel)+0.5)*float64(sourceSize)/float64(targetSize) - 0.5
	position = min(max(position, 0), float64(sourceSize-1))
	lower := int(position)
	return sourceStart + lower, sourceStart + min(lower+1, sourceSize-1), position - float64(lower)
}

func interpolate(upperLeft, upperRight, lowerLeft, lowerRight uint32, x, y float64) uint16 {
	top := float64(upperLeft)*(1-x) + float64(upperRight)*x
	bottom := float64(lowerLeft)*(1-x) + float64(lowerRight)*x
	return uint16(math.Round(top*(1-y) + bottom*y))
}
