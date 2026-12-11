// Package audio contains PCM helpers, Opus encode/decode and WAV packaging.
package audio

import (
	"bytes"
	"encoding/binary"
	"math"
)

// BytesToPCM converts little-endian 16-bit samples to int16.
func BytesToPCM(b []byte) []int16 {
	out := make([]int16, len(b)/2)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(b[i*2:]))
	}
	return out
}

// PCMToBytes converts int16 samples to little-endian bytes.
func PCMToBytes(p []int16) []byte {
	out := make([]byte, len(p)*2)
	for i, v := range p {
		binary.LittleEndian.PutUint16(out[i*2:], uint16(v))
	}
	return out
}

// Resample converts mono PCM between sample rates with linear interpolation.
func Resample(in []int16, from, to int) []int16 {
	if from == to || len(in) == 0 {
		return in
	}
	n := int(int64(len(in)) * int64(to) / int64(from))
	out := make([]int16, n)
	ratio := float64(from) / float64(to)
	for i := range out {
		pos := float64(i) * ratio
		j := int(pos)
		frac := pos - float64(j)
		a := float64(in[min(j, len(in)-1)])
		b := float64(in[min(j+1, len(in)-1)])
		out[i] = int16(a + (b-a)*frac)
	}
	return out
}

// RMS returns the root mean square amplitude of samples.
func RMS(p []int16) float64 {
	if len(p) == 0 {
		return 0
	}
	var sum float64
	for _, v := range p {
		f := float64(v)
		sum += f * f
	}
	return math.Sqrt(sum / float64(len(p)))
}

// WAV wraps mono 16-bit PCM in a WAV container.
func WAV(pcm []int16, sampleRate int) []byte {
	var buf bytes.Buffer
	dataLen := uint32(len(pcm) * 2)
	buf.WriteString("RIFF")
	binary.Write(&buf, binary.LittleEndian, 36+dataLen)
	buf.WriteString("WAVEfmt ")
	binary.Write(&buf, binary.LittleEndian, uint32(16))
	binary.Write(&buf, binary.LittleEndian, uint16(1)) // PCM
	binary.Write(&buf, binary.LittleEndian, uint16(1)) // mono
	binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*2))
	binary.Write(&buf, binary.LittleEndian, uint16(2))
	binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	binary.Write(&buf, binary.LittleEndian, dataLen)
	buf.Write(PCMToBytes(pcm))
	return buf.Bytes()
}

// ParseWAV extracts mono PCM and sample rate from a 16-bit WAV file. Stereo is downmixed.
func ParseWAV(b []byte) ([]int16, int, bool) {
	if len(b) < 12 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, 0, false
	}
	var rate, channels, bits int
	pos := 12
	for pos+8 <= len(b) {
		id := string(b[pos : pos+4])
		size := int(binary.LittleEndian.Uint32(b[pos+4:]))
		body := pos + 8
		switch id {
		case "fmt ":
			if body+16 > len(b) {
				return nil, 0, false
			}
			channels = int(binary.LittleEndian.Uint16(b[body+2:]))
			rate = int(binary.LittleEndian.Uint32(b[body+4:]))
			bits = int(binary.LittleEndian.Uint16(b[body+14:]))
		case "data":
			end := body + size
			if end > len(b) || size == 0xFFFFFFFF || size == 0 {
				end = len(b)
			}
			if bits != 16 || channels == 0 {
				return nil, 0, false
			}
			pcm := BytesToPCM(b[body:end])
			if channels > 1 {
				mono := make([]int16, len(pcm)/channels)
				for i := range mono {
					var s int
					for c := 0; c < channels; c++ {
						s += int(pcm[i*channels+c])
					}
					mono[i] = int16(s / channels)
				}
				pcm = mono
			}
			return pcm, rate, true
		}
		pos = body + size + size%2
	}
	return nil, 0, false
}
