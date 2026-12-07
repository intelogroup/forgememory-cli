package artifacts

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/klauspost/compress/zstd"
)

// zstdMagic starts every zstd frame. Stored evidence is text, so a plain file
// never starts with it; openFile uses it to tell a compressed file from a plain one.
var zstdMagic = []byte{0x28, 0xB5, 0x2F, 0xFD}

// compressedReader decompresses as it reads and closes both layers.
type compressedReader struct {
	*zstd.Decoder
	file *os.File
}

func (c compressedReader) Close() error {
	c.Decoder.Close()
	return c.file.Close()
}

type plainReader struct {
	*bufio.Reader
	file *os.File
}

func (p plainReader) Close() error { return p.file.Close() }

// openFile opens path and returns its decompressed content.
func openFile(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	br := bufio.NewReaderSize(f, 1<<16)
	head, _ := br.Peek(len(zstdMagic))
	if !bytes.Equal(head, zstdMagic) {
		return plainReader{br, f}, nil
	}
	dec, err := zstd.NewReader(br)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("open compressed artifact: %w", err)
	}
	return compressedReader{dec, f}, nil
}

// isCompressed reports whether the file at path is a zstd frame.
func isCompressed(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	head := make([]byte, len(zstdMagic))
	n, _ := io.ReadFull(f, head)
	return bytes.Equal(head[:n], zstdMagic), nil
}

// compressInPlace replaces the plain file at path with a zstd copy of the same
// bytes. It re-reads the new file, checks the content hash equals wantSHA, and
// only then renames it over the original, so any failure leaves the original.
// It returns the bytes saved; 0 means the file was left as it was.
func compressInPlace(path, wantSHA string) (int64, error) {
	before, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	src, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(filepath.Dir(path), ".zst-*")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	enc, err := zstd.NewWriter(tmp, zstd.WithEncoderLevel(zstd.SpeedBetterCompression))
	if err != nil {
		tmp.Close()
		return 0, err
	}
	if _, err := io.Copy(enc, src); err != nil {
		enc.Close()
		tmp.Close()
		return 0, err
	}
	if err := enc.Close(); err != nil {
		tmp.Close()
		return 0, err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	check, err := openFile(tmpName)
	if err != nil {
		return 0, err
	}
	h := sha256.New()
	_, err = io.Copy(h, check)
	check.Close()
	if err != nil {
		return 0, fmt.Errorf("verify compressed copy: %w", err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != wantSHA {
		return 0, fmt.Errorf("compressed copy of %s hashes to %s, want %s; original kept", path, got, wantSHA)
	}
	after, err := os.Stat(tmpName)
	if err != nil {
		return 0, err
	}
	if after.Size() >= before.Size() {
		return 0, nil
	}
	if err := os.Rename(tmpName, path); err != nil {
		return 0, err
	}
	return before.Size() - after.Size(), nil
}
