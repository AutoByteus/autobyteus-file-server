// Package xdr holds the wire format the door and the file server share: XDR values, ONC RPC call and reply headers, and
// the record marking that frames them on a stream. It knows nothing about files.
package xdr

import "encoding/binary"

// Reader decodes XDR values from one record. A value that is not there leaves the reader failed; the caller checks OK
// once, after reading all it needs.
type Reader struct {
	b      []byte
	failed bool
}

func NewReader(b []byte) *Reader { return &Reader{b: b} }

// OK says whether everything read so far was there.
func (r *Reader) OK() bool { return !r.failed }

// Rest is what has not been read.
func (r *Reader) Rest() []byte { return r.b }

func (r *Reader) take(n int) []byte {
	padded := (n + 3) &^ 3
	if r.failed || n < 0 || padded > len(r.b) {
		r.failed = true
		return nil
	}
	v := r.b[:n:n]
	r.b = r.b[padded:]
	return v
}

func (r *Reader) Uint32() uint32 {
	if b := r.take(4); b != nil {
		return binary.BigEndian.Uint32(b)
	}
	return 0
}

func (r *Reader) Uint64() uint64 {
	high := uint64(r.Uint32())
	return high<<32 | uint64(r.Uint32())
}

func (r *Reader) Bool() bool { return r.Uint32() != 0 }

// Fixed reads n bytes of fixed length opaque data.
func (r *Reader) Fixed(n int) []byte { return r.take(n) }

// Opaque reads variable length opaque data of at most max bytes.
func (r *Reader) Opaque(max int) []byte {
	n := r.Uint32()
	if r.failed || n > uint32(max) {
		r.failed = true
		return nil
	}
	return r.take(int(n))
}

func (r *Reader) String(max int) string { return string(r.Opaque(max)) }

// Writer builds one record.
type Writer struct{ b []byte }

func (w *Writer) Bytes() []byte { return w.b }

// Len is how many bytes have been written.
func (w *Writer) Len() int { return len(w.b) }

func (w *Writer) Uint32(v uint32) *Writer {
	w.b = binary.BigEndian.AppendUint32(w.b, v)
	return w
}

func (w *Writer) Uint64(v uint64) *Writer {
	w.b = binary.BigEndian.AppendUint64(w.b, v)
	return w
}

func (w *Writer) Bool(v bool) *Writer {
	if v {
		return w.Uint32(1)
	}
	return w.Uint32(0)
}

// Fixed writes fixed length opaque data, padded to four bytes.
func (w *Writer) Fixed(v []byte) *Writer {
	w.b = append(w.b, v...)
	for len(w.b)%4 != 0 {
		w.b = append(w.b, 0)
	}
	return w
}

// Opaque writes variable length opaque data.
func (w *Writer) Opaque(v []byte) *Writer { return w.Uint32(uint32(len(v))).Fixed(v) }

func (w *Writer) String(v string) *Writer { return w.Opaque([]byte(v)) }

// Truncate drops everything written after the first n bytes.
func (w *Writer) Truncate(n int) { w.b = w.b[:n] }
