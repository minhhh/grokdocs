package embed

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTokenizerFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tokenizer.json")
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatalf("write tokenizer.json: %v", err)
	}
	return path
}

const unigramVocab = `{
  "model": {
    "type": "Unigram",
    "unk_id": 0,
    "vocab": [
      ["<unk>", 0.0],
      ["<s>", 0.0],
      ["</s>", 0.0],
      ["<pad>", 0.0],
      ["▁hello", -1.0],
      ["▁world", -1.5],
      ["▁", -2.0],
      ["hello", -3.0],
      ["h", -4.0],
      ["! ", -5.0],
      [42, -6.0],
      ["only-score"]
    ]
  }
}`

func TestNewTokenizerRejectsBadInput(t *testing.T) {
	if _, err := NewTokenizer(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Fatal("expected error for missing file")
	}

	badJSON := writeTokenizerFile(t, "{not json")
	if _, err := NewTokenizer(badJSON); err == nil {
		t.Fatal("expected error for malformed json")
	}

	unsupported := writeTokenizerFile(t, `{"model":{"type":"BPE"}}`)
	_, err := NewTokenizer(unsupported)
	if err == nil || !strings.Contains(err.Error(), "unsupported tokenizer type") {
		t.Fatalf("expected unsupported type error, got %v", err)
	}
}

func TestNewTokenizerLoadsUnigram(t *testing.T) {
	tok, err := NewTokenizer(writeTokenizerFile(t, unigramVocab))
	if err != nil {
		t.Fatalf("NewTokenizer failed: %v", err)
	}

	u, ok := tok.(*UnigramTokenizer)
	if !ok {
		t.Fatalf("expected *UnigramTokenizer, got %T", tok)
	}
	if u.unkID != 0 {
		t.Errorf("expected unk id 0, got %d", u.unkID)
	}
	if u.bosID != 1 || u.eosID != 2 || u.padID != 3 {
		t.Errorf("unexpected special ids: bos=%d eos=%d pad=%d", u.bosID, u.eosID, u.padID)
	}
	if u.maxTokenLen != 6 {
		t.Errorf("expected max token length 6, got %d", u.maxTokenLen)
	}
	if _, ok := u.vocab["only-score"]; ok {
		t.Error("vocab entry with no score should be skipped")
	}
}

func TestUnigramEncode(t *testing.T) {
	tok, err := NewTokenizer(writeTokenizerFile(t, unigramVocab))
	if err != nil {
		t.Fatalf("NewTokenizer failed: %v", err)
	}

	ids, mask, types := tok.Encode("Hello World", 8)
	want := []int64{1, 4, 5, 2, 3, 3, 3, 3}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("input id %d: want %d, got %d (all: %v)", i, want[i], ids[i], ids)
		}
	}
	for i, m := range mask {
		if i < 4 && m != 1 {
			t.Errorf("attention mask %d should be 1, got %d", i, m)
		}
		if i >= 4 && m != 0 {
			t.Errorf("attention mask %d should be 0, got %d", i, m)
		}
	}
	for i, id := range types {
		if id != 0 {
			t.Errorf("token type id %d should be 0, got %d", i, id)
		}
	}
}

func TestUnigramEncodeTruncatesToMaxLength(t *testing.T) {
	tok, err := NewTokenizer(writeTokenizerFile(t, unigramVocab))
	if err != nil {
		t.Fatalf("NewTokenizer failed: %v", err)
	}

	ids, mask, _ := tok.Encode("hello world", 3)
	if len(ids) != 3 {
		t.Fatalf("expected 3 ids, got %d", len(ids))
	}
	if ids[0] != 1 || ids[1] != 4 || ids[2] != 2 {
		t.Errorf("expected [bos, ▁hello, eos], got %v", ids)
	}
	if mask[2] != 1 {
		t.Errorf("eos should be attended, mask %v", mask)
	}
}

func TestUnigramEncodeUnknownCharactersBecomeUnk(t *testing.T) {
	tok, err := NewTokenizer(writeTokenizerFile(t, unigramVocab))
	if err != nil {
		t.Fatalf("NewTokenizer failed: %v", err)
	}

	ids, _, _ := tok.Encode("zzz", 8)
	if ids[1] != 6 {
		t.Fatalf("expected the word boundary token at 1, got %d (%v)", ids[1], ids)
	}
	for i := 2; i < 5; i++ {
		if ids[i] != 0 {
			t.Fatalf("expected unk token at %d, got %d (%v)", i, ids[i], ids)
		}
	}
	if ids[5] != 2 {
		t.Errorf("expected eos after the unknowns, got %v", ids)
	}
}

func TestUnigramUnkTokenFallsBack(t *testing.T) {
	u := &UnigramTokenizer{vocab: map[string]int32{"<s>": 1}, scores: map[string]float64{}}
	u.unkID = 99
	if got := u.unkToken(); got != "<unk>" {
		t.Errorf("expected <unk> fallback, got %q", got)
	}
}

func TestViterbiEmptyAndNoVocab(t *testing.T) {
	u := &UnigramTokenizer{vocab: map[string]int32{}, scores: map[string]float64{}, unkID: 7}
	if got := u.viterbi(""); got != nil {
		t.Errorf("expected nil for empty input, got %v", got)
	}
	if got := u.viterbi("abc"); len(got) != 3 || got[0] != 7 {
		t.Errorf("expected one unk per rune when vocab is empty, got %v", got)
	}
}

func TestSentencePiecePreTokenize(t *testing.T) {
	if got := sentencePiecePreTokenize(""); got != nil {
		t.Errorf("expected nil for empty text, got %v", got)
	}

	got := sentencePiecePreTokenize("one\ttwo")
	want := []string{"▁one", "two"}
	if len(got) != len(want) {
		t.Fatalf("want %v, got %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("token %d: want %q, got %q", i, want[i], got[i])
		}
	}

	joined := sentencePiecePreTokenize("one two")
	if len(joined) != 1 || joined[0] != "▁one▁two" {
		t.Errorf("spaces become the meta character, want one joined token, got %v", joined)
	}
}

func TestSplitOnWhitespace(t *testing.T) {
	if got := splitOnWhitespace(""); got != nil {
		t.Errorf("expected nil for empty string, got %v", got)
	}

	got := splitOnWhitespace("a  b\tc\n")
	want := []string{"a", "b", "c"}
	if len(got) != len(want) {
		t.Fatalf("want %v, got %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("token %d: want %q, got %q", i, want[i], got[i])
		}
	}
}

const wordPieceVocab = `{
  "model": {
    "type": "WordPiece",
    "unk_token": "[UNK]",
    "continuing_subword_prefix": "##",
    "vocab": {
      "[PAD]": 0,
      "[UNK]": 1,
      "[CLS]": 2,
      "[SEP]": 3,
      "[MASK]": 4,
      "hello": 5,
      "world": 6,
      "##s": 7,
      "!": 8
    }
  }
}`

func TestNewTokenizerLoadsWordPiece(t *testing.T) {
	tok, err := NewTokenizer(writeTokenizerFile(t, wordPieceVocab))
	if err != nil {
		t.Fatalf("NewTokenizer failed: %v", err)
	}

	w, ok := tok.(*WordPieceTokenizer)
	if !ok {
		t.Fatalf("expected *WordPieceTokenizer, got %T", tok)
	}
	if w.clsID != 2 || w.sepID != 3 || w.padID != 0 || w.unkID != 1 || w.maskID != 4 {
		t.Errorf("unexpected special ids: cls=%d sep=%d pad=%d unk=%d mask=%d", w.clsID, w.sepID, w.padID, w.unkID, w.maskID)
	}
}

func TestWordPieceEncode(t *testing.T) {
	tok, err := NewTokenizer(writeTokenizerFile(t, wordPieceVocab))
	if err != nil {
		t.Fatalf("NewTokenizer failed: %v", err)
	}

	ids, mask, types := tok.Encode("Hello worlds!", 10)
	want := []int64{2, 5, 6, 7, 8, 3, 0, 0, 0, 0}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("input id %d: want %d, got %d (all: %v)", i, want[i], ids[i], ids)
		}
	}
	if mask[5] != 1 || mask[6] != 0 {
		t.Errorf("unexpected attention mask %v", mask)
	}
	for i, id := range types {
		if id != 0 {
			t.Errorf("token type id %d should be 0, got %d", i, id)
		}
	}
}

func TestWordPieceEncodeTruncates(t *testing.T) {
	tok, err := NewTokenizer(writeTokenizerFile(t, wordPieceVocab))
	if err != nil {
		t.Fatalf("NewTokenizer failed: %v", err)
	}

	ids, _, _ := tok.Encode("hello world", 4)
	if len(ids) != 4 {
		t.Fatalf("expected 4 ids, got %d", len(ids))
	}
	if ids[0] != 2 || ids[3] != 3 {
		t.Errorf("expected cls and sep to survive truncation, got %v", ids)
	}
}

func TestWordPieceLongWordBecomesUnk(t *testing.T) {
	tok, err := NewTokenizer(writeTokenizerFile(t, wordPieceVocab))
	if err != nil {
		t.Fatalf("NewTokenizer failed: %v", err)
	}

	ids, _, _ := tok.Encode(strings.Repeat("a", 51), 8)
	if ids[1] != 1 {
		t.Errorf("expected unk for a word over the window, got %v", ids)
	}
}

func TestWordPieceUnknownPieceBecomesUnk(t *testing.T) {
	w := &WordPieceTokenizer{
		vocab:       map[string]int32{"[UNK]": 1},
		idToToken:   map[int32]string{1: "[UNK]"},
		unkID:       1,
		subwordPref: "##",
	}
	got := w.wordpiece("abc")
	if len(got) != 1 || got[0] != 1 {
		t.Errorf("expected a single unk piece, got %v", got)
	}
}

func TestBertNormalize(t *testing.T) {
	cases := map[string]string{
		"Caf\u00e9\u0001": "cafe",
		"Tab\there":       "tab\there",
		"MiXeD":           "mixed",
	}
	for in, want := range cases {
		if got := bertNormalize(in); got != want {
			t.Errorf("bertNormalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBertPreTokenize(t *testing.T) {
	got := bertPreTokenize("a, b!")
	want := []string{"a", ",", "b", "!"}
	if len(got) != len(want) {
		t.Fatalf("want %v, got %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("token %d: want %q, got %q", i, want[i], got[i])
		}
	}
	if got := bertPreTokenize("   "); got != nil {
		t.Errorf("expected nil for whitespace only, got %v", got)
	}
}
