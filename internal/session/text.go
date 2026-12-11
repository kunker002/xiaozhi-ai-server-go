package session

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Splitter cuts streamed LLM text into speakable sentences.
type Splitter struct {
	buf   strings.Builder
	first bool
}

func NewSplitter() *Splitter { return &Splitter{first: true} }

var hardStops = "。！？；!?;\n…~"
var softStops = "，,、：:"

// Push adds text and returns the sentences completed by it.
func (s *Splitter) Push(text string) []string {
	var out []string
	for _, r := range text {
		s.buf.WriteRune(r)
		cur := s.buf.String()
		n := utf8.RuneCountInString(cur)
		hard := strings.ContainsRune(hardStops, r)
		// The first sentence is cut early at a comma so speech starts sooner.
		soft := strings.ContainsRune(softStops, r) && (s.first && n >= 6 || n >= 40)
		if (hard && n >= 2) || soft {
			if t := CleanForSpeech(cur); t != "" {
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
	t := strings.TrimSpace(b.String())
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
