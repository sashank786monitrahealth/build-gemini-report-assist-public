package speech

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func wav(rate uint32, data []byte) []byte {
	var b bytes.Buffer
	w := func(v any) { binary.Write(&b, binary.LittleEndian, v) }
	b.WriteString("RIFF")
	w(uint32(36 + len(data)))
	b.WriteString("WAVEfmt ")
	w(uint32(16))
	w(uint16(1))
	w(uint16(1))
	w(rate)
	w(rate * 2)
	w(uint16(2))
	w(uint16(16))
	b.WriteString("data")
	w(uint32(len(data)))
	b.Write(data)
	return b.Bytes()
}

func TestPCM(t *testing.T) {
	data := []byte{1, 2, 3, 4}
	if got, err := PCM(wav(24000, data), "audio/wav"); err != nil || !bytes.Equal(got, data) {
		t.Fatal(got, err)
	}
	if got, err := PCM(data, "audio/L16;codec=pcm;rate=24000"); err != nil || !bytes.Equal(got, data) {
		t.Fatal(got, err)
	}
	for _, bad := range [][]byte{wav(16000, data), []byte("RIFF1234WAVE"), data} {
		if _, err := PCM(bad, "audio/wav"); err == nil {
			t.Error("expected an error")
		}
	}
}
