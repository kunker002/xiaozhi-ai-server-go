package audio

import (
	"fmt"

	"github.com/hraban/opus"
)

// OpusDecoder decodes mono Opus packets to PCM at a fixed sample rate.
type OpusDecoder struct {
	dec  *opus.Decoder
	buf  []int16
	Rate int
}

func NewOpusDecoder(rate int) (*OpusDecoder, error) {
	d, err := opus.NewDecoder(rate, 1)
	if err != nil {
		return nil, err
	}
	// 120ms is the largest Opus frame.
	return &OpusDecoder{dec: d, buf: make([]int16, rate*120/1000), Rate: rate}, nil
}

func (d *OpusDecoder) Decode(packet []byte) ([]int16, error) {
	n, err := d.dec.Decode(packet, d.buf)
	if err != nil {
		return nil, err
	}
	out := make([]int16, n)
	copy(out, d.buf[:n])
	return out, nil
}

// OpusEncoder splits PCM into fixed-duration frames and encodes each one.
type OpusEncoder struct {
	enc       *opus.Encoder
	frameSize int
	pending   []int16
	out       []byte
}

func NewOpusEncoder(rate, frameMs int) (*OpusEncoder, error) {
	e, err := opus.NewEncoder(rate, 1, opus.AppVoIP)
	if err != nil {
		return nil, err
	}
	_ = e.SetComplexity(5)
	return &OpusEncoder{enc: e, frameSize: rate * frameMs / 1000, out: make([]byte, 4000)}, nil
}

// Encode appends pcm to the pending buffer and returns all complete frames.
func (e *OpusEncoder) Encode(pcm []int16) ([][]byte, error) {
	e.pending = append(e.pending, pcm...)
	var frames [][]byte
	for len(e.pending) >= e.frameSize {
		f, err := e.encodeFrame(e.pending[:e.frameSize])
		if err != nil {
			return frames, err
		}
		frames = append(frames, f)
		e.pending = e.pending[e.frameSize:]
	}
	return frames, nil
}

// Flush pads the remaining samples with silence and encodes the last frame.
func (e *OpusEncoder) Flush() ([][]byte, error) {
	if len(e.pending) == 0 {
		return nil, nil
	}
	frame := make([]int16, e.frameSize)
	copy(frame, e.pending)
	e.pending = e.pending[:0]
	f, err := e.encodeFrame(frame)
	if err != nil {
		return nil, err
	}
	return [][]byte{f}, nil
}

func (e *OpusEncoder) Reset() { e.pending = e.pending[:0] }

func (e *OpusEncoder) encodeFrame(frame []int16) ([]byte, error) {
	n, err := e.enc.Encode(frame, e.out)
	if err != nil {
		return nil, fmt.Errorf("opus encode: %w", err)
	}
	b := make([]byte, n)
	copy(b, e.out[:n])
	return b, nil
}
