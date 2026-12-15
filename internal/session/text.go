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

// promiseWords are phrases a model uses when it announces a check or an action
// it is about to take ("我查一下", "稍等", "正在执行").
var promiseWords = []string{
	"稍等", "等一下", "等我", "请稍候", "马上查", "我查", "查一下", "查查", "查询一下", "看一下", "看下", "看看",
	"确认一下", "我先", "正在执行", "正在查", "正在帮", "这就去", "马上帮", "马上去", "我去",
}

// PromisesAction reports whether a reply ends on a promise to check or act, rather than on an answer.
func PromisesAction(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	// A question waits for the user ("我先让它起飞，你看可以吗？"): never push the model to act on it.
	if strings.HasSuffix(s, "？") || strings.HasSuffix(s, "?") || strings.HasSuffix(strings.TrimRight(s, "。！!"), "吗") {
		return false
	}
	for _, w := range promiseWords {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}
