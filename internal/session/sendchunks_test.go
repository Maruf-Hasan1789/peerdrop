package session

import (
	"bytes"
	"errors"
	"math/rand"
	"testing"
	"testing/iotest"
)

func collectChunks(t *testing.T, data []byte, size int64, chunk int, shortReads bool) ([]byte, []int64, error) {
	t.Helper()
	var r = bytes.NewReader(data)
	var reader interface{ Read([]byte) (int, error) } = r
	if shortReads {
		reader = iotest.OneByteReader(r) // every Read returns at most 1 byte
	}
	var got []byte
	var offsets []int64
	err := forEachChunk(reader, size, chunk, func(index, offset int64, d []byte) error {
		if offset != index*int64(chunk) {
			t.Errorf("chunk %d at offset %d", index, offset)
		}
		if int64(len(got)) != offset {
			t.Errorf("chunk %d offset %d but %d bytes sent before it", index, offset, len(got))
		}
		offsets = append(offsets, offset)
		got = append(got, d...)
		return nil
	})
	return got, offsets, err
}

func TestForEachChunkHandlesShortReads(t *testing.T) {
	data := make([]byte, 10_000)
	rand.New(rand.NewSource(2)).Read(data)

	got, offsets, err := collectChunks(t, data, int64(len(data)), 4096, true)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Error("data differs")
	}
	if want := []int64{0, 4096, 8192}; len(offsets) != 3 || offsets[2] != want[2] {
		t.Errorf("offsets %v, want %v", offsets, want)
	}
}

func TestForEachChunkFileShrank(t *testing.T) {
	data := make([]byte, 5000)
	_, _, err := collectChunks(t, data, 9000, 4096, false) // offered 9000, only 5000 left
	if !errors.Is(err, ErrFileChanged) {
		t.Fatalf("err = %v, want ErrFileChanged", err)
	}
}

func TestForEachChunkFileGrewSendsOnlyOffered(t *testing.T) {
	data := make([]byte, 9000)
	got, _, err := collectChunks(t, data, 5000, 4096, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5000 {
		t.Errorf("sent %d bytes, want the offered 5000", len(got))
	}
}

func TestForEachChunkEmptyFile(t *testing.T) {
	got, offsets, err := collectChunks(t, nil, 0, 4096, false)
	if err != nil || len(got) != 0 || len(offsets) != 0 {
		t.Errorf("got %d bytes, %d chunks, err %v", len(got), len(offsets), err)
	}
}
