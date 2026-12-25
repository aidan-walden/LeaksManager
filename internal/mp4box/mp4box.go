// Package mp4box walks through the boxes of an MP4 file without reading what is in them.
//
// A parser that builds an object for every box takes gigabytes for a crafted file of a few
// megabytes. Here the number of boxes is limited, and nothing is kept.
package mp4box

import (
	"encoding/binary"
	"errors"
	"io"
)

// ErrDamaged also means a file with too many boxes.
var ErrDamaged = errors.New("the file is a damaged MP4 file")

// A Box is a part of the file, which can have others in it.
type Box struct {
	Kind       string
	Start, End int64 // of its content
}

// Size returns how many bytes the box has in it.
func (b Box) Size() int64 { return b.End - b.Start }

// A Reader walks through the boxes of a file of Size bytes.
type Reader struct {
	R    io.ReaderAt
	Size int64
	Left int // how many more boxes may be read
}

// Next reads the header of the box at offset. It returns io.EOF at the end.
func (r *Reader) Next(offset, end int64) (Box, error) {
	if end-offset < 8 {
		return Box{}, io.EOF
	}
	if r.Left--; r.Left < 0 {
		return Box{}, ErrDamaged
	}
	var header [16]byte
	if _, err := r.R.ReadAt(header[:8], offset); err != nil {
		return Box{}, err
	}
	found := Box{Kind: string(header[4:8]), Start: offset + 8}
	size := int64(binary.BigEndian.Uint32(header[:4]))
	switch size {
	case 0: // up to the end
		size = end - offset
	case 1:
		if _, err := r.R.ReadAt(header[8:], offset+8); err != nil {
			return Box{}, err
		}
		size = int64(binary.BigEndian.Uint64(header[8:]))
		found.Start += 8
	}
	if size < found.Start-offset || size > r.Size-offset {
		return Box{}, ErrDamaged
	}
	found.End = min(offset+size, end)
	return found, nil
}

// Find returns the first box of each kind within parent.
func (r *Reader) Find(parent Box) (map[string]Box, error) {
	found := make(map[string]Box)
	for offset := parent.Start; ; {
		child, err := r.Next(offset, parent.End)
		if errors.Is(err, io.EOF) {
			return found, nil
		} else if err != nil {
			return found, err
		}
		if _, ok := found[child.Kind]; !ok && len(found) < 100 {
			found[child.Kind] = child
		}
		offset = child.End
	}
}
