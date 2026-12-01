package flp

import (
	"bytes"
	"math"
	"strings"
)

type Parameter struct {
	ID    int     `json:"id"`
	Name  string  `json:"name"`
	Value float64 `json:"value"`
	Unit  string  `json:"unit,omitempty"`
}

// The names, order and units follow the author's Lukyan Synth CLAP
// parameter table in granular_synth/src/dsp/parameters.c.
var lukyanParameters = [...]struct{ name, unit string }{
	{"Grain Size", "ms"}, {"Density", "grains/s"}, {"Spray", "ratio"},
	{"Attack", "ms"}, {"Decay", "ms"}, {"Sustain", "ratio"}, {"Release", "ms"},
	{"Master Gain", "ratio"}, {"Lo-Fi Bits", "bits"}, {"Lo-Fi Rate", "multiplier"},
	{"Filter Cutoff", "Hz"}, {"Filter Res", ""},
	{"Phaser Mix", "ratio"}, {"Phaser Rate", "Hz"}, {"Phaser Depth", "ratio"}, {"Phaser Fbk", "ratio"},
	{"Chorus Mix", "ratio"}, {"Chorus Rate", "Hz"}, {"Chorus Depth", "ms"},
	{"Reverb Mix", "ratio"}, {"Reverb Size", "ratio"}, {"Reverb Damp", "ratio"},
	{"Osc 1 Gain", "ratio"}, {"Osc 1 Semi", "semitones"}, {"Osc 1 Morph", "morph"},
	{"Osc 2 Gain", "ratio"}, {"Osc 2 Semi", "semitones"}, {"Osc 2 Morph", "morph"},
	{"Osc 3 Gain", "ratio"}, {"Osc 3 Semi", "semitones"}, {"Osc 3 Morph", "morph"},
}

func decodeLukyanSynth(wrapperState []byte) (string, []Parameter) {
	const prefix, header, preset = 4, 8, 64
	const values = len(lukyanParameters) * 8
	if len(wrapperState) < prefix+header || !bytes.Equal(wrapperState[prefix:prefix+4], []byte("LKYN")) {
		return "", nil
	}
	state := wrapperState[prefix:]
	if u32(state[4:]) != 2 || len(state) != header+values+preset {
		return "", nil
	}
	parameters := make([]Parameter, 0, len(lukyanParameters))
	for i, info := range lukyanParameters {
		value := math.Float64frombits(u64(state[header+i*8:]))
		if !finite(value) {
			return "", nil
		}
		parameters = append(parameters, Parameter{ID: i, Name: info.name, Value: value, Unit: info.unit})
	}
	name, _, _ := bytes.Cut(state[header+values:], []byte{0})
	return strings.ToValidUTF8(string(name), "�"), parameters
}
