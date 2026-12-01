package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

type waveStats struct {
	Frames   uint64   `json:"frames"`
	Rate     uint32   `json:"sample_rate"`
	Channels uint16   `json:"channels"`
	BitDepth uint16   `json:"bits_per_sample"`
	Seconds  float64  `json:"seconds"`
	Peak     float64  `json:"sample_peak_linear"`
	PeakDB   *float64 `json:"sample_peak_dbfs,omitempty"`
	RMSDB    *float64 `json:"rms_dbfs,omitempty"`
}

type waveFormat struct {
	code      uint16
	channels  uint16
	rate      uint32
	alignment uint16
	bits      uint16
}

var little = binary.LittleEndian

// scanWave inspects every interleaved sample using one fixed-size buffer.
func scanWave(path string) (waveStats, error) {
	file, err := openWave(path)
	if err != nil {
		return waveStats{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return waveStats{}, err
	}
	var header [12]byte
	if _, err := io.ReadFull(file, header[:]); err != nil {
		return waveStats{}, err
	}
	if string(header[:4]) != "RIFF" || string(header[8:]) != "WAVE" {
		return waveStats{}, errors.New("ожидался WAV RIFF (до 4 ГБ)")
	}
	end := int64(little.Uint32(header[4:])) + 8
	if end < 12 || end > info.Size() {
		return waveStats{}, errors.New("WAV ещё не записан целиком или повреждён")
	}
	var format waveFormat
	var stats waveStats
	var squareSum float64
	buf := make([]byte, 256*1024)
	var chunk [8]byte
	for offset := int64(12); offset < end; {
		if end-offset < 8 {
			return waveStats{}, errors.New("обрезанный заголовок блока WAV")
		}
		if _, err := file.ReadAt(chunk[:], offset); err != nil {
			return waveStats{}, err
		}
		size := int64(little.Uint32(chunk[4:]))
		payload := offset + 8
		offset = payload + size + size%2
		if offset > end {
			return waveStats{}, errors.New("обрезанный блок WAV")
		}
		switch string(chunk[:4]) {
		case "fmt ":
			if format.code != 0 {
				return waveStats{}, errors.New("несколько форматов в одном WAV")
			}
			format, err = readWaveFormat(io.NewSectionReader(file, payload, size))
			if err != nil {
				return waveStats{}, err
			}
		case "data":
			if format.code == 0 || size%int64(format.alignment) != 0 {
				return waveStats{}, errors.New("неверная длина или формат аудиоданных WAV")
			}
			count, peak, squares, err := scanSamples(io.NewSectionReader(file, payload, size), buf, format)
			if err != nil {
				return waveStats{}, err
			}
			stats.Frames += count
			stats.Peak = math.Max(stats.Peak, peak)
			squareSum += squares
		}
	}
	if stats.Frames == 0 {
		return waveStats{}, errors.New("WAV не содержит ни одного аудиокадра")
	}
	current, err := file.Stat()
	if err != nil {
		return waveStats{}, err
	}
	if current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
		return waveStats{}, errors.New("WAV изменился во время проверки")
	}
	stats.Channels, stats.Rate, stats.BitDepth = format.channels, format.rate, format.bits
	stats.Seconds = float64(stats.Frames) / float64(stats.Rate)
	if stats.Peak > 0 {
		db := 20 * math.Log10(stats.Peak)
		stats.PeakDB = &db
	}
	if squareSum > 0 {
		db := 10 * math.Log10(squareSum/float64(stats.Frames*uint64(stats.Channels)))
		stats.RMSDB = &db
	}
	return stats, nil
}

func readWaveFormat(r *io.SectionReader) (waveFormat, error) {
	var raw [40]byte
	if _, err := io.ReadFull(r, raw[:16]); err != nil {
		return waveFormat{}, err
	}
	f := waveFormat{
		code: little.Uint16(raw[:]), channels: little.Uint16(raw[2:]),
		rate: little.Uint32(raw[4:]), alignment: little.Uint16(raw[12:]), bits: little.Uint16(raw[14:]),
	}
	if f.code == 0xfffe {
		if _, err := io.ReadFull(r, raw[16:]); err != nil {
			return waveFormat{}, err
		}
		guidTail := [14]byte{0, 0, 0, 0, 16, 0, 128, 0, 0, 170, 0, 56, 155, 113}
		if little.Uint16(raw[16:]) < 22 || [14]byte(raw[26:40]) != guidTail {
			return waveFormat{}, errors.New("неподдерживаемый тип WAVE_FORMAT_EXTENSIBLE")
		}
		f.code = little.Uint16(raw[24:])
	}
	pcm := f.code == 1 && (f.bits == 8 || f.bits == 16 || f.bits == 24 || f.bits == 32)
	float := f.code == 3 && f.bits == 32
	if !pcm && !float {
		return waveFormat{}, fmt.Errorf("неподдерживаемый WAV: код %d, %d бит", f.code, f.bits)
	}
	if f.channels == 0 || f.channels > 64 || f.rate == 0 || f.alignment != f.channels*(f.bits/8) {
		return waveFormat{}, errors.New("некорректный формат WAV")
	}
	return f, nil
}

func scanSamples(r *io.SectionReader, buf []byte, f waveFormat) (frames uint64, peak, squares float64, err error) {
	width := int(f.bits / 8)
	buf = buf[:len(buf)/int(f.alignment)*int(f.alignment)]
	for remaining := r.Size(); remaining > 0; {
		n := int(min(int64(len(buf)), remaining))
		if _, err := io.ReadFull(r, buf[:n]); err != nil {
			return 0, 0, 0, err
		}
		for i := 0; i < n; i += width {
			b := buf[i : i+width]
			var sample float64
			switch {
			case f.code == 3:
				sample = float64(math.Float32frombits(little.Uint32(b)))
				if math.IsNaN(sample) || math.IsInf(sample, 0) {
					return 0, 0, 0, errors.New("WAV содержит NaN или Infinity")
				}
			case width == 1:
				sample = (float64(b[0]) - 128) / 128
			case width == 2:
				sample = float64(int16(little.Uint16(b))) / 32768
			case width == 3:
				v := int32(b[0]) | int32(b[1])<<8 | int32(b[2])<<16
				sample = float64(v<<8>>8) / 8388608
			case width == 4:
				sample = float64(int32(little.Uint32(b))) / 2147483648
			}
			peak = math.Max(peak, math.Abs(sample))
			squares += sample * sample
		}
		remaining -= int64(n)
		frames += uint64(n / int(f.alignment))
	}
	return frames, peak, squares, nil
}
