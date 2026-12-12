package session

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Splitter cuts streamed LLM text into passages for TTS.
//
// Every TTS request starts fresh, so cutting at each comma or short sentence
// makes the reply sound choppy: the intonation resets and small gaps appear
// between requests. Only the first passage is kept short so speech starts
// quickly; after that, sentences are grouped into longer passages that end on
// a sentence end or paragraph break.
type Splitter struct {
	buf   strings.Builder
	first bool
}

func NewSplitter() *Splitter { return &Splitter{first: true} }

const (
	sentenceEnds = "。！？!?"
	softStops    = "，,、：:；;…~"
	// First passage: end at the first sentence end, or at a comma once it is long.
	firstMinRunes     = 6
	firstSoftMinRunes = 24
	// Later passages: group sentences until at least this many characters.
	passageMinRunes = 60
	// A paragraph break ends a passage once it has this many characters.
	paragraphMinRunes = 16
	// Never let a passage grow past this; cut at the next stop of any kind.
	passageMaxRunes = 160
)

// Push adds text and returns the passages completed by it.
func (s *Splitter) Push(text string) []string {
	var out []string
	for _, r := range text {
		s.buf.WriteRune(r)
		n := utf8.RuneCountInString(s.buf.String())
		end := strings.ContainsRune(sentenceEnds, r)
		soft := strings.ContainsRune(softStops, r)
		var cut bool
		if s.first {
			cut = end && n >= firstMinRunes || (soft || r == '\n') && n >= firstSoftMinRunes
		} else {
			cut = end && n >= passageMinRunes || r == '\n' && n >= paragraphMinRunes ||
				(end || soft || r == '\n') && n >= passageMaxRunes
		}
		if cut {
			if t := CleanForSpeech(s.buf.String()); t != "" {
				out = append(out, t)
				s.first = false
			}
			s.buf.Reset()
		}
	}
	return out
}

// Flush returns any remaining text.
func (s *Splitter) Flush() string {
	t := CleanForSpeech(s.buf.String())
	s.buf.Reset()
	return t
}

// CleanForSpeech strips markdown symbols and emoji that TTS should not read.
func CleanForSpeech(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '*' || r == '#' || r == '`' || r == '_' || r == '>' || r == '|':
			continue
		case isEmoji(r):
			continue
		}
		b.WriteRune(r)
	}
	// Line breaks inside a passage become pauses the TTS can read naturally.
	t := strings.TrimSpace(strings.NewReplacer("\r\n", "，", "\n", "，").Replace(b.String()))
	t = strings.Trim(t, "，")
	// Drop fragments made only of punctuation.
	for _, r := range t {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return t
		}
	}
	return ""
}

func isEmoji(r rune) bool {
	return (r >= 0x1F300 && r <= 0x1FAFF) || (r >= 0x2600 && r <= 0x27BF) || (r >= 0x1F000 && r <= 0x1F2FF) || r == 0xFE0F || r == 0x200D
}

// NormalizeCommand removes punctuation and spaces, for wake/exit word matching.
func NormalizeCommand(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

var emojiEmotion = map[rune]string{
	'😊': "happy", '😄': "laughing", '😂': "funny", '😢': "sad", '😠': "angry", '😭': "crying",
	'😍': "loving", '😳': "embarrassed", '😲': "surprised", '😱': "shocked", '🤔': "thinking",
	'😉': "winking", '😎': "cool", '😌': "relaxed", '🤤': "delicious", '😘': "kissy",
	'😏': "confident", '😴': "sleepy", '😜': "silly", '🙄': "confused", '😶': "neutral",
}

// DetectEmotion returns the device emotion for the first known emoji in s.
func DetectEmotion(s string) (string, string, bool) {
	for _, r := range s {
		if e, ok := emojiEmotion[r]; ok {
			return string(r), e, true
		}
	}
	return "", "", false
}
