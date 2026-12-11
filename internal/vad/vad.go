// Package vad implements a lightweight energy-based voice activity detector.
package vad

import "github.com/kunker002/xiaozhi-ai-server-go/internal/audio"

type Event int

const (
	None Event = iota
	SpeechStart
	SpeechEnd
)

// Detector tracks speech state across 16kHz PCM chunks.
type Detector struct {
	Threshold  float64
	MinSilence int // samples
	MinSpeech  int // samples
	rate       int
	speaking   bool
	speechRun  int
	silenceRun int
	noiseFloor float64
}

func New(threshold float64, minSilenceMs, minSpeechMs, rate int) *Detector {
	return &Detector{
		Threshold:  threshold,
		MinSilence: minSilenceMs * rate / 1000,
		MinSpeech:  minSpeechMs * rate / 1000,
		rate:       rate,
	}
}

func (d *Detector) Speaking() bool { return d.speaking }

func (d *Detector) Reset() {
	d.speaking = false
	d.speechRun = 0
	d.silenceRun = 0
}

// Feed processes a chunk and reports a state transition, if any.
func (d *Detector) Feed(pcm []int16) Event {
	frame := d.rate / 50 // 20ms
	ev := None
	for off := 0; off < len(pcm); off += frame {
		end := min(off+frame, len(pcm))
		chunk := pcm[off:end]
		rms := audio.RMS(chunk)
		// Adaptive floor: speech must exceed both the threshold and 3x ambient noise.
		if !d.speaking {
			if d.noiseFloor == 0 {
				d.noiseFloor = rms
			} else {
				d.noiseFloor = d.noiseFloor*0.95 + rms*0.05
			}
		}
		voiced := rms > d.Threshold && rms > d.noiseFloor*2.5
		n := len(chunk)
		if voiced {
			d.speechRun += n
			d.silenceRun = 0
			if !d.speaking && d.speechRun >= d.rate/10 { // 100ms of voice starts speech
				d.speaking = true
				ev = SpeechStart
			}
		} else {
			d.silenceRun += n
			if !d.speaking {
				d.speechRun = 0
			}
			if d.speaking && d.silenceRun >= d.MinSilence {
				d.speaking = false
				enough := d.speechRun >= d.MinSpeech
				d.speechRun = 0
				if enough {
					ev = SpeechEnd
				}
			}
		}
	}
	return ev
}
