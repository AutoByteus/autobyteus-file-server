package xdr

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestARecordIsReadWhole(t *testing.T) {
	var stream bytes.Buffer
	WriteRecord(&stream, []byte("one"))
	// A record in two fragments.
	stream.Write(binary.BigEndian.AppendUint32(nil, 2))
	stream.WriteString("tw")
	stream.Write(binary.BigEndian.AppendUint32(nil, lastFragment|1))
	stream.WriteString("o")
	for _, want := range []string{"one", "two"} {
		record, err := ReadRecord(&stream)
		if err != nil || string(record) != want {
			t.Fatalf("%q %v, want %q", record, err, want)
		}
	}
}

func TestARecordThatIsTooLargeIsNotRead(t *testing.T) {
	for _, head := range []uint32{lastFragment | (MaxRecord + 1), 0, 0x7fffffff} {
		if _, err := ReadRecord(bytes.NewReader(binary.BigEndian.AppendUint32(nil, head))); err != ErrRecord {
			t.Fatalf("%x: %v", head, err)
		}
	}
}

func TestAValueThatIsNotThereFailsTheRead(t *testing.T) {
	r := NewReader((&Writer{}).Uint32(100).Bytes())
	if r.Opaque(1000); r.OK() {
		t.Fatal("read what is not there")
	}
	r = NewReader((&Writer{}).String("longer than allowed").Bytes())
	if r.String(4); r.OK() {
		t.Fatal("read more than allowed")
	}
}

// The door answers for the server while there is no stream; the client has to be able to read that answer.
func TestAFailedReplyHasTheShapeOfItsCall(t *testing.T) {
	for procedure, words := range map[uint32]int{1: 0, 3: 1, 7: 2, 14: 4, 15: 3, 21: 2} {
		reply := Failure(Call{XID: 3, Program: ProgramNFS, Procedure: procedure}, StatusIO)
		if len(reply) != 24+4+4*words {
			t.Fatalf("procedure %d: %d bytes", procedure, len(reply))
		}
	}
	if len(Failure(Call{Program: ProgramMount, Procedure: ProcedureMount}, StatusIO)) != 28 || len(Failure(Call{Program: ProgramNFS}, StatusIO)) != 24 {
		t.Fatal("mount and null")
	}
}
