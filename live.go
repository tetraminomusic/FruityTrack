package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"

	"flmultitack/flp"
)

const requestMIDI = "\xf0\x7dFLMQ"
const requestSelectionMIDI = "\xf0\x7dFLMS"
const answerMIDI = "\xf0\x7dFLMA"
const creditMIDI = "\xf0\x7dFLMC"

type liveSession struct {
	Schema       int    `json:"schema_version"`
	Start        int64  `json:"start_tick"`
	End          int64  `json:"end_tick_exclusive"`
	PPQ          uint16 `json:"ppq"`
	SongMode     bool   `json:"song_mode"`
	Changed      int    `json:"changed_flag"`
	ProjectTitle string `json:"project_title"`
}

type midiReply struct {
	nonce    string
	sequence uint64
	pending  map[uint64][]byte
	line     []byte
	size     int
	records  []json.RawMessage
	session  *liveSession
	done     bool
}

func (r *midiReply) frame(frame []byte) error {
	prefix := answerMIDI + r.nonce
	if len(frame) <= len(prefix)+7 || !bytes.HasPrefix(frame, []byte(prefix)) || frame[len(frame)-1] != 0xf7 {
		return nil
	}
	frame = frame[len(prefix) : len(frame)-1]
	sequence, err := strconv.ParseUint(string(frame[:6]), 16, 24)
	if err != nil {
		return errors.New("неверный номер пакета MIDI")
	}
	if sequence < r.sequence || r.pending[sequence] != nil {
		return errors.New("FL Studio ответила дважды. Оставьте MIDI-мост активным в одном окне")
	}
	if sequence-r.sequence > 512 || r.size+len(frame) > 16<<20 {
		return errors.New("потеряны MIDI-пакеты или снимок плагинов слишком большой")
	}
	r.size += len(frame) - 6
	r.pending[sequence] = bytes.Clone(frame[6:])
	for {
		payload, ok := r.pending[r.sequence]
		if !ok {
			return nil
		}
		delete(r.pending, r.sequence)
		r.sequence++
		r.line = append(r.line, payload...)
		for {
			n := bytes.IndexByte(r.line, '\n')
			if n < 0 {
				break
			}
			if err := r.record(r.line[:n]); err != nil {
				return err
			}
			r.line = r.line[n+1:]
		}
	}
}

func (r *midiReply) record(raw []byte) error {
	var field struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &field); err != nil {
		return fmt.Errorf("неверные данные MIDI-моста: %w", err)
	}
	switch field.Type {
	case "error":
		return errors.New(field.Message)
	case "session":
		if r.session != nil {
			return errors.New("несколько сессий ответили на MIDI-запрос")
		}
		r.session = &liveSession{}
		if err := json.Unmarshal(raw, r.session); err != nil {
			return err
		}
		if r.session.Schema != 1 || r.session.Changed != 0 {
			return errors.New("снимок требует сохранённый проект и совместимую версию MIDI-скрипта")
		}
	case "complete":
		r.done = true
	case "insert", "channel", "plugin", "parameter", "notice", "send":
	default:
		return errors.New("неизвестный тип записи MIDI-моста")
	}
	if r.session == nil {
		return errors.New("MIDI-мост не прислал заголовок сессии")
	}
	r.records = append(r.records, bytes.Clone(raw))
	return nil
}

func saveLive(ctx context.Context, job *exportJob) (*flp.Selection, error) {
	reply, selection, err := readLive(ctx, job, receiveLive)
	if err != nil {
		return nil, err
	}
	if err := writeJSON(filepath.Join(job.Root, projectDir, "live-plugins.json"), struct {
		Schema  int               `json:"schema_version"`
		Records []json.RawMessage `json:"records"`
	}{1, reply.records}); err != nil {
		return nil, err
	}
	return selection, nil
}

func saveSelection(ctx context.Context, job *exportJob) (*flp.Selection, error) {
	_, selection, err := readLive(ctx, job, receiveSelection)
	return selection, err
}

func readLive(ctx context.Context, job *exportJob, receive func(context.Context) (*midiReply, error)) (*midiReply, *flp.Selection, error) {
	if err := job.verifySource(); err != nil {
		return nil, nil, err
	}
	windows := studioWindows()
	if len(windows) != 1 || windows[0] != job.Window {
		return nil, nil, errors.New("для MIDI-снимка оставьте открытым только выбранный проект FL Studio")
	}
	reply, err := receive(ctx)
	if err != nil {
		return nil, nil, err
	}
	session := reply.session
	if session == nil || !session.SongMode || session.Start < 0 || session.End <= session.Start || session.End >= 1<<31 {
		return nil, nil, errors.New("включите Song и выделите диапазон на линейке Playlist")
	}
	if session.PPQ != job.PPQ {
		return nil, nil, errors.New("PPQ открытого проекта отличается от копии FLP. Подготовьте новый пакет")
	}
	selection := &flp.Selection{Start: uint32(session.Start), End: uint32(session.End)}
	return reply, selection, nil
}
