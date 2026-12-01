package flp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// Project contains decoded fields from the saved copy, separate from live FL data.
type Project struct {
	Version           string         `json:"fl_version"`
	Build             uint32         `json:"fl_build"`
	Title             string         `json:"title,omitempty"`
	Author            string         `json:"author,omitempty"`
	Genre             string         `json:"genre,omitempty"`
	Tempo             float64        `json:"initial_bpm,omitempty"`
	PPQ               uint16         `json:"ppq"`
	Meter             *[2]byte       `json:"initial_time_signature,omitempty"`
	Selection         *Selection     `json:"saved_selection,omitempty"`
	ActiveArrangement *uint16        `json:"saved_arrangement_id,omitempty"`
	Channels          []*Channel     `json:"channels"`
	Arrangements      []*Arrangement `json:"arrangements"`
	Patterns          []*Pattern     `json:"patterns"`
	Mixer             []*Insert      `json:"mixer"`
	MixerValues       []MixerValue   `json:"mixer_values_raw,omitempty"`
	AutomationLinks   []Link         `json:"automation_links_raw,omitempty"`
	EventCounts       map[byte]int   `json:"event_counts"`
	Warnings          []string       `json:"warnings,omitempty"`
}

type Selection struct {
	Start uint32 `json:"start_tick"`
	End   uint32 `json:"end_tick_exclusive"`
}

type Channel struct {
	ID          uint16  `json:"id"`
	Type        *byte   `json:"type_code,omitempty"`
	Name        string  `json:"name,omitempty"`
	Sample      string  `json:"sample_path,omitempty"`
	Enabled     *bool   `json:"enabled,omitempty"`
	MixerTarget *int    `json:"mixer_target,omitempty"`
	Pan         *int32  `json:"pan_raw,omitempty"`
	Volume      *int32  `json:"volume_raw,omitempty"`
	Plugin      *Plugin `json:"plugin,omitempty"`
	Automation  []Point `json:"automation_points,omitempty"`
}

type Plugin struct {
	Internal   string      `json:"internal_name,omitempty"`
	Name       string      `json:"name,omitempty"`
	Label      string      `json:"label,omitempty"`
	Vendor     string      `json:"vendor,omitempty"`
	Path       string      `json:"binary_path,omitempty"`
	Format     string      `json:"format,omitempty"`
	CLAPID     string      `json:"clap_id,omitempty"`
	Preset     string      `json:"preset,omitempty"`
	Parameters []Parameter `json:"parameters,omitempty"`

	StateBytes  int    `json:"state_bytes,omitempty"`
	StateSHA256 string `json:"state_sha256,omitempty"`
	StateEvent  *int   `json:"state_event_index,omitempty"`
}

type Point struct {
	Tick    float64 `json:"tick"`
	Value   float64 `json:"value"`
	Tension float32 `json:"tension"`
	Flags   uint32  `json:"shape_flags_raw"`
}

type Arrangement struct {
	ID     uint16   `json:"id"`
	Name   string   `json:"name,omitempty"`
	Clips  []Clip   `json:"clips"`
	Tracks []*Track `json:"playlist_tracks,omitempty"`
}

type Track struct {
	Number  uint32 `json:"number"`
	Name    string `json:"name,omitempty"`
	Enabled bool   `json:"enabled"`
}

type Clip struct {
	Tick   uint32 `json:"tick"`
	Length uint32 `json:"length_ticks"`
	Track  uint16 `json:"playlist_track"`
	Kind   string `json:"kind"`
	ID     uint16 `json:"source_id"`
	Group  uint16 `json:"group,omitempty"`
	Flags  uint16 `json:"flags_raw"`
}

type Pattern struct {
	ID     uint16         `json:"id"`
	Name   string         `json:"name,omitempty"`
	Notes  [][13]uint32   `json:"note_rows,omitempty"`
	Events []PatternEvent `json:"event_automation,omitempty"`
}

type PatternEvent struct {
	Position uint32  `json:"position_raw"`
	Event    uint16  `json:"event_id_raw"`
	Channel  byte    `json:"channel_raw"`
	Flags    byte    `json:"flags_raw"`
	Value    float32 `json:"value_raw"`
}

type Insert struct {
	Order          int    `json:"file_order"`
	Name           string `json:"name,omitempty"`
	Flags          uint32 `json:"flags_raw"`
	Enabled        bool   `json:"enabled"`
	EffectsEnabled bool   `json:"effects_enabled"`
	RouteIndices   []int  `json:"active_route_indices_raw,omitempty"`
	Slots          []Slot `json:"effects,omitempty"`
}

type Slot struct {
	Index  uint16  `json:"slot_index"`
	Plugin *Plugin `json:"plugin"`
}

type MixerValue struct {
	ID      byte   `json:"id"`
	Name    string `json:"name,omitempty"`
	Address uint16 `json:"address_raw"`
	Value   int32  `json:"value_raw"`
}

type Link struct {
	SourceChannel   uint16 `json:"source_channel_id_raw"`
	TargetParameter uint16 `json:"target_parameter_raw"`
	TargetAddress   int16  `json:"target_address_raw"`
	Record          string `json:"record_hex"`
}

// NoteColumns describes each array in Pattern.Notes using the saved FL units.
var NoteColumns = []string{"tick", "flags", "channel_id", "length_ticks", "key", "group", "fine_pitch", "release", "midi_channel", "pan", "velocity", "mod_x", "mod_y"}

func (file *File) Decode() (*Project, error) {
	project := &Project{
		Version: file.Version(), Build: file.Build(), Title: file.Title(), Author: file.Artist(),
		Genre: file.InfoText(EvGenre), Tempo: file.Tempo(), PPQ: file.PPQ,
		Channels: []*Channel{}, Patterns: []*Pattern{}, Arrangements: []*Arrangement{}, Mixer: []*Insert{},
		EventCounts: make(map[byte]int),
	}
	if len(file.Events) == 0 || project.PPQ == 0 {
		return nil, fmt.Errorf("в FLP нет событий проекта или задано неверное PPQ")
	}
	patterns := make(map[uint16]*Pattern)
	var channel *Channel
	var pattern *Pattern
	var arrangement *Arrangement
	var track *Track
	var insert *Insert
	var effect *Plugin
	var insertName string
	var num, den byte
	for index, event := range file.Events {
		d := event.Data
		project.EventCounts[event.ID]++
		switch event.ID {
		case 17:
			num = d[0]
		case 18:
			den = d[0]
		case 64:
			channel = &Channel{ID: u16(d)}
			project.Channels = append(project.Channels, channel)
		case 65:
			id := u16(d)
			pattern = patterns[id]
			if pattern == nil {
				pattern = &Pattern{ID: id}
				patterns[id] = pattern
				project.Patterns = append(project.Patterns, pattern)
			}
		case 98:
			if insert != nil && effect != nil {
				insert.Slots = append(insert.Slots, Slot{Index: u16(d), Plugin: effect})
				effect = nil
			}
		case 99:
			channel, track = nil, nil
			arrangement = &Arrangement{ID: u16(d), Clips: []Clip{}}
			project.Arrangements = append(project.Arrangements, arrangement)
		case 100:
			project.ActiveArrangement = pointer(u16(d))
		case 193:
			if pattern != nil {
				pattern.Name = file.text(d)
			}
		case 204:
			insertName = file.text(d)
		case 217:
			if len(d) >= 8 && u32(d[4:]) > u32(d) && u32(d[4:]) < 1<<31 {
				project.Selection = &Selection{u32(d), u32(d[4:])}
			}
		case 223:
			if pattern != nil {
				events, ok := decodePatternEvents(d)
				if ok {
					pattern.Events = append(pattern.Events, events...)
				} else {
					project.warn(index, event)
				}
			}
		case 224:
			if pattern != nil && len(d)%24 == 0 {
				for i := 0; i < len(d); i += 24 {
					n := d[i : i+24]
					row := [13]uint32{u32(n), uint32(u16(n[4:])), uint32(u16(n[6:])), u32(n[8:]),
						uint32(u16(n[12:])), uint32(u16(n[14:])), uint32(n[16]), uint32(n[18]), uint32(n[19]),
						uint32(n[20]), uint32(n[21]), uint32(n[22]), uint32(n[23])}
					pattern.Notes = append(pattern.Notes, row)
				}
			} else if len(d) > 0 {
				project.warn(index, event)
			}
		case 225:
			if len(d)%12 != 0 {
				project.warn(index, event)
				continue
			}
			for i := 0; i < len(d); i += 12 {
				p := d[i : i+12]
				project.MixerValues = append(project.MixerValues, MixerValue{p[4], mixerValueName(p[4]), u16(p[6:]), int32(u32(p[8:]))})
			}
		case 227:
			if len(d) >= 8 {
				project.AutomationLinks = append(project.AutomationLinks, Link{u16(d[2:]), u16(d[4:]), int16(u16(d[6:])), hex.EncodeToString(d)})
			} else {
				project.warn(index, event)
			}
		case 233:
			if arrangement == nil {
				arrangement = &Arrangement{Clips: []Clip{}}
				project.Arrangements = append(project.Arrangements, arrangement)
			}
			clips, ok := decodeClips(d, project.Version)
			if ok {
				arrangement.Clips = append(arrangement.Clips, clips...)
			} else {
				project.warn(index, event)
			}
		case 235:
			if insert != nil {
				for i, v := range d {
					if v == 1 {
						insert.RouteIndices = append(insert.RouteIndices, i)
					}
				}
			}
		case 236:
			channel, effect = nil, nil
			if len(d) >= 8 {
				flags := u32(d[4:])
				insert = &Insert{Order: len(project.Mixer), Name: insertName, Flags: flags, Enabled: flags&8 != 0, EffectsEnabled: flags&4 != 0}
				project.Mixer = append(project.Mixer, insert)
				insertName = ""
			} else {
				project.warn(index, event)
			}
		case 238:
			if arrangement != nil && len(d) >= 13 {
				track = &Track{Number: u32(d), Enabled: d[12] != 0}
				arrangement.Tracks = append(arrangement.Tracks, track)
			}
		case 239:
			if track != nil {
				track.Name = file.text(d)
			}
		case 241:
			if arrangement != nil {
				arrangement.Name = file.text(d)
			}
		case 201, 203, 213:
			if channel != nil {
				readPlugin(file, &channel.Plugin, index, event)
			} else if insert != nil {
				readPlugin(file, &effect, index, event)
			}
			if channel != nil && event.ID == 203 {
				channel.Name = file.text(d)
			}
		default:
			if channel != nil {
				readChannel(project, file, channel, index, event)
			}
		}
	}
	if num > 0 && den > 0 {
		project.Meter = &[2]byte{num, den}
	}
	for _, arrangement := range project.Arrangements {
		used := make(map[uint32]bool)
		for _, clip := range arrangement.Clips {
			used[uint32(clip.Track)] = true
		}
		tracks := arrangement.Tracks[:0]
		for _, track := range arrangement.Tracks {
			if track.Name != "" || !track.Enabled || used[track.Number] {
				tracks = append(tracks, track)
			}
		}
		arrangement.Tracks = tracks
	}
	return project, nil
}

func (p *Project) warn(index int, event Event) {
	p.Warnings = append(p.Warnings, fmt.Sprintf("Unsupported FLP event layout: id=%d, index=%d, size=%d", event.ID, index, len(event.Data)))
}

func readPlugin(file *File, plugin **Plugin, index int, event Event) {
	if event.ID == 201 {
		name := file.text(event.Data)
		if name == "" {
			return
		}
		*plugin = &Plugin{Internal: name, Name: name, Format: "FL"}
	}
	if *plugin == nil && event.ID == 213 {
		*plugin = &Plugin{}
	}
	p := *plugin
	if p == nil {
		return
	}
	switch event.ID {
	case 203:
		p.Label = file.text(event.Data)
	case 213:
		sum := sha256.Sum256(event.Data)
		p.StateBytes, p.StateSHA256, p.StateEvent = len(event.Data), hex.EncodeToString(sum[:]), pointer(index)
		if strings.EqualFold(p.Internal, "Fruity Wrapper") {
			w := parseWrapper(event.Data)
			if w.name != "" {
				p.Name = w.name
			}
			p.Vendor, p.Path, p.Format, p.CLAPID = w.vendor, w.path, formatFromPath(w.path), w.clapID
			if w.clapID == "com.tetramino.lukyansynth" {
				p.Format = "CLAP"
				p.Preset, p.Parameters = decodeLukyanSynth(w.state)
			}
		}
	}
}

func readChannel(project *Project, file *File, channel *Channel, index int, event Event) {
	d := event.Data
	switch event.ID {
	case 0:
		channel.Enabled = pointer(d[0] != 0)
	case 21:
		channel.Type = pointer(d[0])
	case 22:
		channel.MixerTarget = pointer(int(d[0]))
	case 196:
		channel.Sample = file.text(d)
	case 219:
		if len(d) >= 8 && (channel.Type == nil || *channel.Type != 5) {
			channel.Pan, channel.Volume = pointer(int32(u32(d))), pointer(int32(u32(d[4:])))
		}
	case 234:
		points, ok := decodePoints(d)
		if ok {
			channel.Automation = points
		} else {
			project.warn(index, event)
		}
	}
}

func decodePoints(data []byte) ([]Point, bool) {
	const header, size = 21, 24
	if len(data) < header {
		return nil, false
	}
	count := int(u32(data[17:]))
	if count > (len(data)-header)/size {
		return nil, false
	}
	points := make([]Point, 0, count)
	var tick float64
	for i := 0; i < count; i++ {
		p := data[header+i*size:]
		tick += math.Float64frombits(u64(p))
		value := math.Float64frombits(u64(p[8:]))
		tension := math.Float32frombits(u32(p[16:]))
		if !finite(tick) || !finite(value) || !finite(float64(tension)) {
			return nil, false
		}
		points = append(points, Point{tick, value, tension, u32(p[20:])})
	}
	return points, true
}

func decodePatternEvents(data []byte) ([]PatternEvent, bool) {
	const size = 12
	if len(data)%size != 0 {
		return nil, false
	}
	events := make([]PatternEvent, 0, len(data)/size)
	for len(data) >= size {
		value := math.Float32frombits(u32(data[8:]))
		if !finite(float64(value)) {
			return nil, false
		}
		events = append(events, PatternEvent{u32(data), u16(data[4:]), data[6], data[7], value})
		data = data[size:]
	}
	return events, true
}

func decodeClips(data []byte, version string) ([]Clip, bool) {
	if len(data) == 0 {
		return nil, true
	}
	last := uint16(499)
	if strings.HasPrefix(version, "11.") || strings.HasPrefix(version, "10.") {
		last = 198
	}
	for _, size := range []int{88, 80, 60, 32} {
		if len(data)%size != 0 {
			continue
		}
		var clips []Clip
		valid := true
		for i := 0; i < len(data); i += size {
			d := data[i : i+size]
			base, id, rev := u16(d[4:]), u16(d[6:]), u16(d[12:])
			if base != 20480 || rev > last || u32(d) >= 1<<31 || u32(d[8:]) >= 1<<31 {
				valid = false
				break
			}
			kind := "channel"
			if id > base {
				kind, id = "pattern", id-base
			}
			clips = append(clips, Clip{u32(d), u32(d[8:]), last - rev + 1, kind, id, u16(d[14:]), u16(d[18:])})
		}
		if valid {
			return clips, true
		}
	}
	return nil, false
}

func mixerValueName(id byte) string {
	switch id {
	case 0:
		return "slot_enabled"
	case 1:
		return "slot_mix"
	case 192:
		return "volume"
	case 193:
		return "pan"
	case 194:
		return "stereo_separation"
	}
	if id >= 64 && id <= 191 {
		return "send_level"
	}
	return ""
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func (f *File) WriteEventIndex(enc *json.Encoder) error {
	for i, e := range f.Events {
		var value any
		switch {
		case len(e.Data) == 1 && e.ID < 192:
			value = e.Data[0]
		case len(e.Data) == 2 && e.ID < 192:
			value = u16(e.Data)
		case len(e.Data) == 4 && e.ID < 192:
			value = u32(e.Data)
		}
		if err := enc.Encode(struct {
			Index int  `json:"index"`
			ID    byte `json:"id"`
			Bytes int  `json:"bytes"`
			Value any  `json:"unsigned_raw,omitempty"`
		}{i, e.ID, len(e.Data), value}); err != nil {
			return err
		}
	}
	return nil
}
