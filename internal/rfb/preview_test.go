package rfb

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"testing"
)

type testDuplex struct {
	io.Reader
	io.Writer
}

func TestPreviewTerminatesAuthenticationAndKeepsServerInit(t *testing.T) {
	init := make([]byte, 24)
	binary.BigEndian.PutUint16(init, 800)
	binary.BigEndian.PutUint16(init[2:], 600)
	binary.BigEndian.PutUint32(init[20:], 1)
	upstream := append([]byte("RFB 003.008\n\x01\x01\x00\x00\x00\x00"), init...)
	upstream = append(upstream, 'X')
	var guestSent, browserSent bytes.Buffer
	err := InitPreview(context.Background(),
		testDuplex{bytes.NewBufferString("RFB 003.008\n\x01\x00"), &browserSent},
		testDuplex{bytes.NewReader(upstream), &guestSent}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(browserSent.Bytes(), append(append([]byte("RFB 003.008\n\x01\x01\x00\x00\x00\x00"), init...), 'X')) {
		t.Fatalf("wrong display initialization: %x", browserSent.Bytes())
	}
	if !bytes.Equal(guestSent.Bytes(), []byte("RFB 003.008\n\x01\x01")) {
		t.Fatalf("guest did not get shared-view initialization: %x", guestSent.Bytes())
	}
}

func TestPreviewForwardsDisplayRequestsOnly(t *testing.T) {
	allowed := []byte{2, 0, 0, 1, 0, 0, 0, 0, 3, 0, 0, 0, 0, 0, 0, 1, 0, 1}
	for _, inputMessage := range []byte{4, 5, 251, 255} {
		var writes bytes.Buffer
		request := append(append([]byte(nil), allowed...), inputMessage)
		if err := ForwardPreviewUpdates(&writes, bytes.NewReader(request)); err == nil {
			t.Fatalf("input message %d accepted", inputMessage)
		}
		if !bytes.Equal(writes.Bytes(), allowed) {
			t.Fatalf("unapproved data reached the guest for message %d", inputMessage)
		}
	}
}

func TestPreviewDiscardsClipboardAndContinuesDisplayUpdates(t *testing.T) {
	encodings := []byte{2, 0, 0, 3, 0, 0, 0, 7, 0xc0, 0xa1, 0xe5, 0xce, 0, 0, 0, 0}
	clipboardCaps := []byte{6, 0, 0, 0, 0xff, 0xff, 0xff, 0xfc, 1, 0, 0, 1}
	clipboardText := []byte{6, 0, 0, 0, 0, 0, 0, 3, 'a', 'b', 'c'}
	update := []byte{3, 0, 0, 0, 0, 0, 0, 1, 0, 1}
	var writes bytes.Buffer
	request := io.MultiReader(bytes.NewReader(encodings), bytes.NewReader(clipboardCaps), bytes.NewReader(clipboardText), bytes.NewReader(update))
	if err := ForwardPreviewUpdates(&writes, request); err != io.EOF {
		t.Fatal(err)
	}
	want := append([]byte{2, 0, 0, 2, 0, 0, 0, 7, 0, 0, 0, 0}, update...)
	if !bytes.Equal(writes.Bytes(), want) {
		t.Fatalf("unexpected preview messages: %x", writes.Bytes())
	}
}
