// Package flp reads saved FL Studio project events without changing the source.
// The event reader, text decoding, and wrapper basics are from FruityHub (MIT).
package flp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"
)

type Event struct {
	ID   byte
	Data []byte // for fixed-size events: little-endian value bytes
}

// File is a parsed FLP file.
type File struct {
	Format   int16
	Channels uint16
	PPQ      uint16
	Events   []Event
	utf16    bool
}

func readVarint(b []byte, pos int) (int, int, error) {
	v, shift := 0, 0
	for {
		if pos >= len(b) {
			return 0, pos, errors.New("unexpected end of file in varint")
		}
		c := b[pos]
		pos++
		v |= int(c&0x7f) << shift
		if c&0x80 == 0 {
			return v, pos, nil
		}
		shift += 7
		if shift > 35 {
			return 0, pos, errors.New("varint too long")
		}
	}
}

func walk(b []byte, f *File, fn func(id byte, data []byte) bool) error {
	if len(b) < 22 || string(b[0:4]) != "FLhd" {
		return errors.New("не похоже на .flp (нет заголовка FLhd)")
	}
	hsize := binary.LittleEndian.Uint32(b[4:8])
	if hsize != 6 {
		return fmt.Errorf("неожиданный размер заголовка %d", hsize)
	}
	if f != nil {
		f.Format = int16(binary.LittleEndian.Uint16(b[8:10]))
		f.Channels = binary.LittleEndian.Uint16(b[10:12])
		f.PPQ = binary.LittleEndian.Uint16(b[12:14])
	}
	if string(b[14:18]) != "FLdt" {
		return errors.New("нет блока FLdt")
	}
	pos := 22
	end := len(b)
	if dsz := uint64(binary.LittleEndian.Uint32(b[18:22])); dsz <= uint64(len(b)-22) {
		end = 22 + int(dsz)
	} else {
		return errors.New("блок FLdt обрывается до заявленного конца")
	}
	major := 0 // версия FL из события 199 — у FL 2026 событие 172 занимает 1 байт, а не 4
	for pos < end {
		id := b[pos]
		pos++
		var n int
		switch {
		case id < 64:
			n = 1
		case id < 128:
			n = 2
		case id == 172 && major >= 26:
			n = 1
		case id < 192:
			n = 4
		default:
			var err error
			n, pos, err = readVarint(b, pos)
			if err != nil {
				return err
			}
		}
		if pos > end || n < 0 || n > end-pos {
			return fmt.Errorf("событие %d выходит за конец файла", id)
		}
		if id == evFLVersion && major == 0 {
			v := strings.TrimRight(string(b[pos:pos+n]), "\x00")
			major, _ = strconv.Atoi(strings.SplitN(v, ".", 2)[0])
		}
		if !fn(id, b[pos:pos+n]) {
			return nil
		}
		pos += n
	}
	return nil
}

// Parse decodes an FLP event stream.
func Parse(b []byte) (*File, error) {
	f := &File{}
	// Count with the same version-aware walker before allocating. Growing an
	// Event slice repeatedly costs several times its final size on dense FLPs;
	// blob payloads are skipped by length, so this pass does not copy them.
	count := 0
	err := walk(b, f, func(id byte, data []byte) bool {
		count++
		return true
	})
	if err != nil {
		return nil, err
	}
	if count != 0 {
		f.Events = make([]Event, 0, count)
	}
	err = walk(b, nil, func(id byte, data []byte) bool {
		f.Events = append(f.Events, Event{ID: id, Data: data})
		return true
	})
	if err != nil {
		return nil, err
	}
	// Text encoding: UTF-16LE since FL 11.5.
	f.utf16 = true
	if v := f.Version(); v != "" {
		parts := strings.Split(v, ".")
		if len(parts) >= 2 {
			maj, _ := strconv.Atoi(parts[0])
			min, _ := strconv.Atoi(parts[1])
			f.utf16 = maj > 11 || (maj == 11 && min >= 5)
		}
	}
	return f, nil
}

func (f *File) Version() string {
	for _, e := range f.Events {
		if e.ID == evFLVersion {
			return strings.TrimRight(string(e.Data), "\x00")
		}
	}
	return ""
}

func (f *File) text(d []byte) string {
	if f.utf16 && len(d)%2 == 0 {
		u := make([]uint16, 0, len(d)/2)
		for i := 0; i+1 < len(d); i += 2 {
			u = append(u, binary.LittleEndian.Uint16(d[i:]))
		}
		return strings.TrimRight(string(utf16.Decode(u)), "\x00")
	}
	return strings.TrimRight(string(d), "\x00")
}
func formatFromPath(p string) string {
	l := strings.ToLower(strings.TrimRight(p, `/\`))
	switch {
	case strings.HasSuffix(l, ".vst3"):
		return "VST3"
	case strings.HasSuffix(l, ".component"):
		return "AU"
	case strings.HasSuffix(l, ".clap"):
		return "CLAP"
	case strings.HasSuffix(l, ".dll"), strings.HasSuffix(l, ".vst"):
		return "VST2"
	}
	return "VST"
}

type wrapper struct {
	name   string
	vendor string
	path   string
	clapID string
	state  []byte
}

func parseWrapper(data []byte) wrapper {
	var w wrapper
	if len(data) < 4 {
		return w
	}
	data = data[4:]
	for len(data) >= 12 {
		id, size := u32(data), u64(data[4:])
		data = data[12:]
		if size > uint64(len(data)) {
			break
		}
		chunk := data[:size]
		switch id {
		case 53:
			w.state = chunk
		case wrapperName:
			w.name = wrapperText(chunk)
		case wrapperVendor:
			w.vendor = wrapperText(chunk)
		case wrapperPluginPath:
			w.path = wrapperText(chunk)
		case 58:
			w.clapID = wrapperText(chunk)
		}
		data = data[size:]
	}
	return w
}

func wrapperText(chunk []byte) string { return strings.TrimRight(string(chunk), "\x00") }

const (
	evFLVersion       = 199
	wrapperName       = 54
	wrapperPluginPath = 55
	wrapperVendor     = 56
)

const (
	evTitle   = 192 + 2  // 194 TEXT: Project info → Title
	evFLBuild = 128 + 31 // 159 DWORD: номер сборки FL
)

const (
	EvTitle   = evTitle
	EvGenre   = 192 + 14 // 206 TEXT: Project info → Genre
	EvArtists = 192 + 15 // 207 TEXT: Project info → Author (артист)
)

// Title — название проекта из окна Project info в FL Studio.
func (f *File) Title() string { return f.InfoText(evTitle) }

// Tempo — темп проекта (BPM): событие 156 (темп×1000, FL 12+), в старых проектах — 66 (целый темп) и 93 (поправка).
func (f *File) Tempo() float64 {
	var old, fine float64
	for _, e := range f.Events {
		switch {
		case e.ID == evTempo && len(e.Data) >= 4:
			if t := float64(binary.LittleEndian.Uint32(e.Data)) / 1000; t >= 10 && t <= 999 {
				return t
			}
		case e.ID == evTempoOld && len(e.Data) >= 2 && old == 0:
			old = float64(binary.LittleEndian.Uint16(e.Data))
		case e.ID == evTempoFine && len(e.Data) >= 2:
			fine = float64(int16(binary.LittleEndian.Uint16(e.Data))) / 1000
		}
	}
	if old >= 10 && old <= 999 {
		return old + fine
	}
	return 0
}

const (
	evTempo     = 128 + 28 // 156 DWORD: темп × 1000
	evTempoOld  = 64 + 2   // 66 WORD: темп (старые версии FL)
	evTempoFine = 64 + 29  // 93 WORD: поправка темпа в тысячных (старые версии)
)

// Artist — артист (поле Author в Project info).
func (f *File) Artist() string { return f.InfoText(EvArtists) }

// InfoText — текстовое поле Project info (название, артист, жанр).
func (f *File) InfoText(id byte) string {
	for _, e := range f.Events {
		if e.ID == id {
			return f.text(e.Data)
		}
	}
	return ""
}

func (f *File) Build() uint32 {
	for _, e := range f.Events {
		if e.ID == evFLBuild && len(e.Data) == 4 {
			return binary.LittleEndian.Uint32(e.Data)
		}
	}
	return 0
}

func u16(b []byte) uint16   { return binary.LittleEndian.Uint16(b) }
func u32(b []byte) uint32   { return binary.LittleEndian.Uint32(b) }
func u64(b []byte) uint64   { return binary.LittleEndian.Uint64(b) }
func pointer[T any](v T) *T { return &v }
