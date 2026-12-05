package cagemcp

import (
	"bytes"
	"context"
	"encoding/binary"
	"image/png"
	"io"
	"net"
	"testing"
	"time"
)

func TestRFBScreenshotUsesExistingVNCStream(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	done := make(chan error, 1)
	go func() {
		defer close(done)
		if _, err := server.Write([]byte("RFB 003.008\n")); err != nil {
			done <- err
			return
		}
		if err := readN(server, make([]byte, 12)); err != nil {
			done <- err
			return
		}
		if _, err := server.Write([]byte{1, 1}); err != nil {
			done <- err
			return
		}
		if err := readN(server, make([]byte, 1)); err != nil {
			done <- err
			return
		}
		if _, err := server.Write([]byte{0, 0, 0, 0}); err != nil {
			done <- err
			return
		}
		if err := readN(server, make([]byte, 1)); err != nil {
			done <- err
			return
		}
		init := make([]byte, 24)
		binary.BigEndian.PutUint16(init[0:2], 2)
		binary.BigEndian.PutUint16(init[2:4], 2)
		if _, err := server.Write(init); err != nil {
			done <- err
			return
		}
		if err := readN(server, make([]byte, 20)); err != nil {
			done <- err
			return
		}
		if err := readN(server, make([]byte, 8)); err != nil {
			done <- err
			return
		}
		if err := readN(server, make([]byte, 10)); err != nil {
			done <- err
			return
		}
		update := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 2, 0, 2, 0, 0, 0, 0}
		pixels := []byte{
			0, 0, 255, 0, 0, 255, 0, 0,
			255, 0, 0, 0, 255, 255, 255, 0,
		}
		if _, err := server.Write(append(update, pixels...)); err != nil {
			done <- err
			return
		}
		done <- nil
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	shot, err := rfbScreenshot(ctx, client, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(shot))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 2 || img.Bounds().Dy() != 2 {
		t.Fatalf("bounds = %v", img.Bounds())
	}
	r, g, b, a := img.At(0, 0).RGBA()
	if r>>8 != 255 || g>>8 != 0 || b>>8 != 0 || a>>8 != 255 {
		t.Fatalf("pixel = %d,%d,%d,%d", r>>8, g>>8, b>>8, a>>8)
	}
}

func TestKeySym(t *testing.T) {
	for key, want := range map[string]uint32{"Enter": 0xff0d, "a": 'a', "A": 'a', "!": '1'} {
		got, _, err := keySym(key)
		if err != nil || got != want {
			t.Fatalf("%s = %#x, %v", key, got, err)
		}
	}
}

func readN(r io.Reader, data []byte) error {
	_, err := io.ReadFull(r, data)
	return err
}
