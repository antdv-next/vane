package main

import (
	"bytes"
	"image/png"
	"testing"
)

func TestTintAppIconPNG(t *testing.T) {
	// Empty or default white returns the original bytes unchanged.
	if got := tintAppIconPNG(trayIconPNG, ""); !bytes.Equal(got, trayIconPNG) {
		t.Fatal("expected empty color to return original icon bytes")
	}
	if got := tintAppIconPNG(trayIconPNG, "#FFFFFF"); !bytes.Equal(got, trayIconPNG) {
		t.Fatal("expected #FFFFFF to return original icon bytes")
	}

	tinted := tintAppIconPNG(trayIconPNG, "#60a5fa")
	if bytes.Equal(tinted, trayIconPNG) {
		t.Fatal("expected #60a5fa to produce tinted PNG bytes")
	}
	img, err := png.Decode(bytes.NewReader(tinted))
	if err != nil {
		t.Fatalf("failed to decode tinted PNG: %v", err)
	}
	if img.Bounds().Dx() != 1024 || img.Bounds().Dy() != 1024 {
		t.Fatalf("unexpected tinted icon size: %v", img.Bounds())
	}

	// Transparent corner stays transparent.
	_, _, _, a := img.At(10, 10).RGBA()
	if a != 0 {
		t.Fatalf("expected transparent corner, got alpha=%d", a)
	}

	// Dark obsidian tile interior stays #111215.
	r, g, b, a := img.At(200, 200).RGBA()
	if r>>8 != 17 || g>>8 != 18 || b>>8 != 21 || a>>8 != 255 {
		t.Fatalf("expected dark tile (17,18,21,255), got (%d,%d,%d,%d)", r>>8, g>>8, b>>8, a>>8)
	}

	// Pure white Vane mark pixel (400, 500) is tinted to #60a5fa (96, 165, 250).
	r, g, b, a = img.At(400, 500).RGBA()
	if r>>8 != 0x60 || g>>8 != 0xa5 || b>>8 != 0xfa || a>>8 != 255 {
		t.Fatalf("expected tinted mark (96,165,250,255), got (%d,%d,%d,%d)", r>>8, g>>8, b>>8, a>>8)
	}

	// Outer glass rim at (100, 512) stays untouched white.
	r, g, b, _ = img.At(100, 512).RGBA()
	if r != g || g != b {
		t.Fatalf("expected outer rim to stay neutral white, got (%d,%d,%d)", r>>8, g>>8, b>>8)
	}
}
