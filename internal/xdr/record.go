package xdr

import (
	"encoding/binary"
	"errors"
	"io"
)

// MaxRecord bounds one record: the largest write the server offers, with room for its header.
const MaxRecord = 2 << 20

const lastFragment = 1 << 31

var ErrRecord = errors.New("not an RPC record")

// ReadRecord reads one record of a stream (RFC 5531 record marking), joining its fragments.
func ReadRecord(r io.Reader) ([]byte, error) {
	var record []byte
	for {
		var head [4]byte
		if _, err := io.ReadFull(r, head[:]); err != nil {
			return nil, err
		}
		word := binary.BigEndian.Uint32(head[:])
		size := int(word &^ lastFragment)
		if size > MaxRecord-len(record) || (size == 0 && word&lastFragment == 0) {
			return nil, ErrRecord
		}
		at := len(record)
		record = append(record, make([]byte, size)...)
		if _, err := io.ReadFull(r, record[at:]); err != nil {
			return nil, err
		}
		if word&lastFragment != 0 {
			return record, nil
		}
	}
}

// WriteRecord writes a record as one fragment, in one write.
func WriteRecord(w io.Writer, record []byte) error {
	framed := binary.BigEndian.AppendUint32(make([]byte, 0, len(record)+4), lastFragment|uint32(len(record)))
	_, err := w.Write(append(framed, record...))
	return err
}
