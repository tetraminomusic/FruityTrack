//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var winmm = syscall.NewLazyDLL("winmm.dll")

const (
	midiInputName  = "FL Multitack Out"
	midiOutputName = "FL Multitack In"
	midiDone       = 1
)

type midiHeader struct {
	data     *byte
	length   uint32
	recorded uint32
	user     uintptr
	flags    uint32
	next     uintptr
	reserved uintptr
	offset   uint32
	unused   [8]uintptr
}

var midiProcedures = func() map[string]*syscall.LazyProc {
	names := []string{
		"midiInGetNumDevs", "midiOutGetNumDevs", "midiInGetDevCapsW", "midiOutGetDevCapsW",
		"midiInOpen", "midiInClose", "midiInPrepareHeader", "midiInUnprepareHeader",
		"midiInAddBuffer", "midiInStart", "midiInReset",
		"midiOutOpen", "midiOutClose", "midiOutPrepareHeader", "midiOutUnprepareHeader",
		"midiOutLongMsg", "midiOutReset",
	}
	procs := make(map[string]*syscall.LazyProc, len(names))
	for _, name := range names {
		procs[name] = winmm.NewProc(name)
	}
	return procs
}()

func mm(name string, args ...uintptr) error {
	result, _, _ := midiProcedures[name].Call(args...)
	if result != 0 {
		return fmt.Errorf("%s: ошибка MIDI %d", name, result)
	}
	return nil
}

func midiPort(kind, name string) (uintptr, error) {
	count, _, _ := winmm.NewProc("midi" + kind + "GetNumDevs").Call()
	size := uintptr(76)
	if kind == "Out" {
		size = 84
	}
	for i := uintptr(0); i < count; i++ {
		var caps struct {
			_    [8]byte
			name [32]uint16
			_    [4]uint32
		}
		result, _, _ := midiProcedures["midi"+kind+"GetDevCapsW"].Call(i, uintptr(unsafe.Pointer(&caps)), size)
		if result == 0 && syscall.UTF16ToString(caps.name[:]) == name {
			return i, nil
		}
	}
	return 0, fmt.Errorf("порт %q отсутствует. Проверьте два порта loopMIDI и настройки FL Studio", name)
}

type midiBlock struct {
	save    runtime.Pinner
	header  midiHeader
	payload []byte
}

func newMIDIBuffer(size int) *midiBlock {
	b := &midiBlock{payload: make([]byte, size)}
	b.header.data = &b.payload[0]
	b.header.length = uint32(size)
	b.save.Pin(&b.header)
	b.save.Pin(&b.payload[0])
	return b
}

func (b *midiBlock) call(proc string, port uintptr) error {
	err := mm(proc, port, uintptr(unsafe.Pointer(&b.header)), unsafe.Sizeof(b.header))
	runtime.KeepAlive(b)
	return err
}

func sendMIDIControl(port uintptr, prefix, nonce string) error {
	data := prefix + nonce + "\xf7"
	block := newMIDIBuffer(len(data))
	defer block.save.Unpin()
	copy(block.payload, data)
	if err := block.call("midiOutPrepareHeader", port); err != nil {
		return err
	}
	defer block.call("midiOutUnprepareHeader", port)
	if err := block.call("midiOutLongMsg", port); err != nil {
		return err
	}
	defer mm("midiOutReset", port)
	deadline := time.Now().Add(2 * time.Second)
	for atomic.LoadUint32(&block.header.flags)&midiDone == 0 {
		if time.Now().After(deadline) {
			return errors.New("MIDI-порт не принял запрос")
		}
		time.Sleep(5 * time.Millisecond)
	}
	return nil
}

func receiveLive(ctx context.Context) (*midiReply, error) {
	return receiveMIDI(ctx, requestMIDI)
}

func receiveSelection(ctx context.Context) (*midiReply, error) {
	return receiveMIDI(ctx, requestSelectionMIDI)
}

func receiveMIDI(ctx context.Context, request string) (*midiReply, error) {
	var random [6]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	reply := &midiReply{nonce: hex.EncodeToString(random[:]), pending: make(map[uint64][]byte)}
	input, err := midiPort("In", midiInputName)
	if err != nil {
		return nil, err
	}
	output, err := midiPort("Out", midiOutputName)
	if err != nil {
		return nil, err
	}
	in, out := new(uintptr), new(uintptr)
	var pin runtime.Pinner
	pin.Pin(in)
	pin.Pin(out)
	defer pin.Unpin()
	if err := mm("midiInOpen", uintptr(unsafe.Pointer(in)), input, 0, 0, 0); err != nil {
		return nil, err
	}
	var buffers []*midiBlock
	defer func() {
		mm("midiInReset", *in)
		for _, b := range buffers {
			b.call("midiInUnprepareHeader", *in)
			b.save.Unpin()
		}
		mm("midiInClose", *in)
	}()
	if err := mm("midiOutOpen", uintptr(unsafe.Pointer(out)), output, 0, 0, 0); err != nil {
		return nil, err
	}
	defer mm("midiOutClose", *out)
	for range 64 {
		b := newMIDIBuffer(512)
		if err := b.call("midiInPrepareHeader", *in); err != nil {
			b.save.Unpin()
			return nil, err
		}
		buffers = append(buffers, b)
		if err := b.call("midiInAddBuffer", *in); err != nil {
			return nil, err
		}
	}
	if err := mm("midiInStart", *in); err != nil {
		return nil, err
	}
	if err := sendMIDIControl(*out, request, reply.nonce); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	last := time.Now()
	lastGrant := time.Now()
	grant := uint64(64)
	ticker := time.NewTicker(6 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("снимок FL Studio прерван: %w", ctx.Err())
		case <-ticker.C:
		}
		previous := reply.sequence
		for _, b := range buffers {
			if atomic.LoadUint32(&b.header.flags)&midiDone == 0 {
				continue
			}
			count := int(b.header.recorded)
			if count <= len(b.payload) {
				if err := reply.frame(b.payload[:count]); err != nil {
					return nil, err
				}
			}
			if err := b.call("midiInAddBuffer", *in); err != nil {
				return nil, err
			}
		}
		for reply.sequence >= grant {
			grant += 64
			if err := sendMIDIControl(*out, creditMIDI, reply.nonce+fmt.Sprintf("%06x", grant)); err != nil {
				return nil, err
			}
			lastGrant = time.Now()
		}
		if reply.done {
			return reply, nil
		}
		if reply.sequence > previous {
			last = time.Now()
		}
		if reply.sequence > 0 && time.Since(last) > 2*time.Second && time.Since(lastGrant) > 2*time.Second {
			if err := sendMIDIControl(*out, creditMIDI, reply.nonce+fmt.Sprintf("%06x", grant)); err != nil {
				return nil, err
			}
			lastGrant = time.Now()
		}
		if time.Since(last) > 60*time.Second {
			return nil, errors.New("FL Studio не ответила или потерялся MIDI-пакет. Проверьте настройки моста")
		}
	}
}
