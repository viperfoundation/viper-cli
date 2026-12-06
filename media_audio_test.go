package main

import (
	"encoding/binary"
	"math"
	"os"
	osexec "os/exec"
	"path/filepath"
	"testing"
)

// sineWAV is `secs` seconds of a 440 Hz tone, 16-bit mono PCM.
func sineWAV(path string, rate int, secs float64) error {
	n := int(float64(rate) * secs)
	b := make([]byte, 44+2*n)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(36+2*n))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], uint32(rate))
	binary.LittleEndian.PutUint32(b[28:], uint32(rate*2))
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(2*n))
	for i := 0; i < n; i++ {
		binary.LittleEndian.PutUint16(b[44+2*i:], uint16(int16(12000*math.Sin(2*math.Pi*440*float64(i)/float64(rate)))))
	}
	return os.WriteFile(path, b, 0o600)
}

// encodeVoiceM4A makes the app's voice format (AAC, 44.1 kHz, mono, 32 kbit/s) with macOS afconvert; the app's recorder
// (Viper/VoiceMessage.swift) writes the same.
func encodeVoiceM4A(wav, m4a string) error {
	return osexec.Command("afconvert", "-f", "m4af", "-d", "aac@44100", "-c", "1", "-b", "32000", wav, m4a).Run()
}

func wavSeconds(path string) (float64, error) {
	b, err := os.ReadFile(path)
	if err != nil || len(b) < 44 {
		return 0, err
	}
	// afconvert's WAV has more chunks than 44 bytes; find "data"
	for i := 12; i+8 < len(b); {
		sz := int(binary.LittleEndian.Uint32(b[i+4:]))
		if string(b[i:i+4]) == "data" {
			rate := float64(binary.LittleEndian.Uint32(b[24:]))
			return float64(sz) / 2 / rate, nil
		}
		i += 8 + sz
	}
	return 0, os.ErrInvalid
}

// TestSineThroughTheVoiceFormat: a sine goes into an m4a the way the app makes one and comes back with the same length.
func TestSineThroughTheVoiceFormat(t *testing.T) {
	if _, err := osexec.LookPath("afconvert"); err != nil {
		t.Skip("afconvert is macOS only")
	}
	dir := t.TempDir()
	wav, m4a, back := filepath.Join(dir, "in.wav"), filepath.Join(dir, "vm.m4a"), filepath.Join(dir, "out.wav")
	if err := sineWAV(wav, 44100, 3.0); err != nil {
		t.Fatal(err)
	}
	if err := encodeVoiceM4A(wav, m4a); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(m4a)
	if st.Size() < 5000 || st.Size() > 30000 { // 3 s at 32 kbit/s is about 12 kB
		t.Fatalf("m4a is %d bytes, want ~12000 for 3 s at 32 kbit/s", st.Size())
	}
	b, _ := os.ReadFile(m4a)
	if string(b[4:8]) != "ftyp" {
		t.Fatal("not an MP4 container")
	}
	if err := osexec.Command("afconvert", "-f", "WAVE", "-d", "LEI16@16000", "-c", "1", m4a, back).Run(); err != nil {
		t.Fatal(err)
	}
	secs, err := wavSeconds(back)
	if err != nil || math.Abs(secs-3.0) > 0.1 {
		t.Fatalf("decoded %.3f s, want 3.0 (%v)", secs, err)
	}
	if nativeAudioSecondsFn != nil { // the native decoder the transcriber uses (build tag viperllm)
		s, err := nativeAudioSecondsFn(m4a)
		if err != nil || math.Abs(s-3.0) > 0.1 {
			t.Fatalf("native decode %.3f s (%v)", s, err)
		}
	}
}
