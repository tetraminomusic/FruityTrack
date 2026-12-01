package flp

import (
	"encoding/binary"
	"math"
	"testing"
)

func TestModernProjectEvents(t *testing.T) {
	var file File
	file.PPQ = 96
	file.Events = []Event{
		{ID: 199, Data: []byte("26.1.3.5336\x00")},
		{ID: 65, Data: []byte{1, 0}},
		{ID: 224, Data: append([]byte{0, 0, 0, 0, 0, 64, 2, 0, 96, 0, 0, 0, 60}, make([]byte, 11)...)},
		{ID: 64, Data: []byte{2, 0}},
		{ID: 21, Data: []byte{5}},
		{ID: 227, Data: []byte{0, 0, 2, 0, 3, 0, 0x02, 0x20}},
		{ID: 99, Data: []byte{0, 0}},
	}
	points := make([]byte, 69)
	binary.LittleEndian.PutUint32(points[17:], 2)
	binary.LittleEndian.PutUint64(points[21:], math.Float64bits(12))
	binary.LittleEndian.PutUint64(points[29:], math.Float64bits(.9))
	binary.LittleEndian.PutUint64(points[45:], math.Float64bits(24))
	binary.LittleEndian.PutUint64(points[53:], math.Float64bits(.2))
	file.Events = append(file.Events[:6], Event{ID: 234, Data: points}, file.Events[6])
	clip := make([]byte, 88)
	binary.LittleEndian.PutUint16(clip[4:], 20480)
	binary.LittleEndian.PutUint16(clip[6:], 2)
	binary.LittleEndian.PutUint32(clip[8:], 48)
	binary.LittleEndian.PutUint16(clip[12:], 499)
	file.Events = append(file.Events, Event{ID: 233, Data: clip})
	project, err := file.Decode()
	if err != nil {
		t.Fatal(err)
	}
	if len(project.Warnings) != 0 ||
		project.Channels[0].Automation[1].Tick != 36 ||
		project.Patterns[0].Notes[0][4] != 60 ||
		project.Arrangements[0].Clips[0].Track != 1 ||
		project.Arrangements[0].Clips[0].ID != 2 ||
		project.AutomationLinks[0].SourceChannel != 2 {
		t.Fatalf("metadata associations are incorrect: %+v", project)
	}
}

func TestDecodeFLPRejectsTruncation(t *testing.T) {
	data := append([]byte("FLhd\x06\x00\x00\x00\x00\x00\x01\x00\x60\x00FLdt\x03\x00\x00\x00"), 0, 0)
	if _, err := Parse(data); err == nil {
		t.Fatal("parser accepted unfinished save")
	}
}

func TestLukyanSynthState(t *testing.T) {
	state := make([]byte, 4+8+8*len(lukyanParameters)+64)
	copy(state[4:], "LKYN")
	binary.LittleEndian.PutUint32(state[8:], 2)
	binary.LittleEndian.PutUint64(state[12:], math.Float64bits(37.5))
	copy(state[12+8*len(lukyanParameters):], "Синтетический пресет")
	name, parameters := decodeLukyanSynth(state)
	if name != "Синтетический пресет" || len(parameters) != 31 ||
		parameters[0] != (Parameter{0, "Grain Size", 37.5, "ms"}) {
		t.Fatalf("unexpected Lukyan state: %q, %+v", name, parameters)
	}
	state[8] = 3
	if _, parameters := decodeLukyanSynth(state); parameters != nil {
		t.Fatal("an unsupported state version was decoded")
	}
}
