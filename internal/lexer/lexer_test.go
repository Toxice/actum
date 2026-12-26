package lexer

import (
	"reflect"
	"strings"
	"testing"
)

func lex(t *testing.T, src string) []Token {
	t.Helper()
	toks, err := Lex("t.act", []byte(src))
	if err != nil {
		t.Fatalf("Lex(%q): %v", src, err)
	}
	return toks
}

func kinds(toks []Token) []Kind {
	var ks []Kind
	for _, tk := range toks {
		ks = append(ks, tk.Kind)
	}
	return ks
}

func wantKinds(t *testing.T, src string, want ...Kind) []Token {
	t.Helper()
	toks := lex(t, src)
	if got := kinds(toks); !reflect.DeepEqual(got, want) {
		t.Fatalf("Lex(%q) kinds\n got %v\nwant %v", src, got, want)
	}
	return toks
}

func TestLexBasic(t *testing.T) {
	toks := wantKinds(t, "let x = 1", Ident, Ident, Assign, Int, Newline, EOF)
	if toks[1].Text != "x" || toks[3].Text != "1" {
		t.Fatalf("texts: %+v", toks)
	}
	if p := toks[1].Pos.String(); p != "t.act:1:5" {
		t.Fatalf("pos %s", p)
	}
}

func TestLexPunct(t *testing.T) {
	wantKinds(t, "( ) [ ] { } , . : = == != < <= > >= + - * / % ? | =>",
		LParen, RParen, LBrack, RBrack, LBrace, RBrace, Comma, Dot, Colon, Assign,
		Eq, Neq, Lt, Le, Gt, Ge, Plus, Minus, Star, Slash, Percent, Question, Bar, Arrow, Newline, EOF)
	wantKinds(t, "and or not true false null", And, Or, Not, True, False, Null, Newline, EOF)
	// v1 operators are gone, and the error says what to write instead
	for _, bad := range []string{"a ?? b", "a |> f()", "a -> b", "a?.b"} {
		if _, err := Lex("t.act", []byte(bad)); err == nil || err.Code != "parse_error" || err.Fix == "" {
			t.Fatalf("%q: want parse_error with fix, got %v", bad, err)
		}
	}
}

func TestLexWordsAreIdents(t *testing.T) {
	wantKinds(t, "action test timeout fail", Ident, Ident, Ident, Ident, Newline, EOF)
}

func TestLexDurations(t *testing.T) {
	toks := wantKinds(t, "500ms 30s 5m 2h 1d", Duration, Duration, Duration, Duration, Duration, Newline, EOF)
	var got []string
	for _, tk := range toks[:5] {
		got = append(got, tk.Text)
	}
	if want := []string{"500ms", "30s", "5m", "2h", "1d"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestLexNumbers(t *testing.T) {
	toks := wantKinds(t, "1_000 3.14 x.0 -3", Int, Float, Ident, Dot, Int, Minus, Int, Newline, EOF)
	if toks[0].Text != "1000" || toks[1].Text != "3.14" {
		t.Fatalf("got %q %q", toks[0].Text, toks[1].Text)
	}
	for _, bad := range []string{"5x", "1_", "2.5s"} {
		if _, err := Lex("t.act", []byte(bad)); err == nil || err.Code != "parse_error" || err.Fix == "" {
			t.Fatalf("%q: want parse_error with fix, got %v", bad, err)
		}
	}
}

func TestLexPathInts(t *testing.T) {
	toks := wantKinds(t, "_.0.1", Ident, Dot, Int, Dot, Int, Newline, EOF)
	if toks[2].Text != "0" || toks[4].Text != "1" {
		t.Fatalf("texts: %+v", toks)
	}
}

func TestLexStrings(t *testing.T) {
	toks := wantKinds(t, `"a\nb \"q\" \{x} {name}" "" "hi {name.trim()} end"`, Str, Str, Str, Newline, EOF)
	if want := `a\nb \"q\" \{x} {name}`; toks[0].Text != want {
		t.Fatalf("got %q want %q", toks[0].Text, want)
	}
	if toks[1].Text != "" {
		t.Fatalf("empty string: %q", toks[1].Text)
	}
	if want := `hi {name.trim()} end`; toks[2].Text != want {
		t.Fatalf("got %q want %q", toks[2].Text, want)
	}

	toks = wantKinds(t, "\"\"\"line one\n  \"quoted\" {x}\nline three\"\"\" let", StrTriple, Ident, Newline, EOF)
	if want := "line one\n  \"quoted\" {x}\nline three"; toks[0].Text != want {
		t.Fatalf("got %q want %q", toks[0].Text, want)
	}
	if toks[1].Pos.Line != 3 {
		t.Fatalf("line after triple string = %d", toks[1].Pos.Line)
	}

	if _, err := Lex("t.act", []byte(`"bad \q"`)); err == nil || err.Code != "parse_error" {
		t.Fatalf("unknown escape: %v", err)
	}
	// a {…} part holds no quote and no newline
	for _, bad := range []string{`"a {f("x")} b"`, `"{\"a\":1}"`, "\"\"\"{a\n}\"\"\""} {
		if _, err := Lex("t.act", []byte(bad)); err == nil || err.Code != "parse_error" || !strings.Contains(err.Fix, `\{`) {
			t.Fatalf("%q: want parse_error naming \\{, got %v", bad, err)
		}
	}
}

func TestLexRawStrings(t *testing.T) {
	toks := wantKinds(t, `r"^\d{4}-\d{2}-\d{2}$" r"C:\Users\docs\" r""`, StrRaw, StrRaw, StrRaw, Newline, EOF)
	if want := `^\d{4}-\d{2}-\d{2}$`; toks[0].Text != want {
		t.Fatalf("got %q want %q", toks[0].Text, want)
	}
	if want := `C:\Users\docs\`; toks[1].Text != want {
		t.Fatalf("got %q want %q", toks[1].Text, want)
	}
	if toks[2].Text != "" {
		t.Fatalf("empty raw string: %q", toks[2].Text)
	}

	toks = wantKinds(t, "r\"\"\"multi\\nline \"quoted\" {raw}\nline 2\"\"\" r\"\"\"\"\"\" r", StrRawTriple, StrRawTriple, Ident, Newline, EOF)
	if want := "multi\\nline \"quoted\" {raw}\nline 2"; toks[0].Text != want {
		t.Fatalf("got %q want %q", toks[0].Text, want)
	}
	if toks[1].Text != "" {
		t.Fatalf("empty triple raw string: %q", toks[1].Text)
	}
	if toks[2].Text != "r" || toks[2].Pos.Line != 2 {
		t.Fatalf("after raw triple: %+v", toks[2])
	}

	// r not immediately followed by " stays an Ident
	wantKinds(t, `r.total r == 1 r "x" raw"x"`, Ident, Dot, Ident, Ident, Eq, Int, Ident, Str, Ident, Str, Newline, EOF)

	// unterminated raw strings and raw newline in single-line r"..."
	for _, bad := range []string{"r\"abc\ndef\"", `r"abc`, `r"""abc`} {
		if _, err := Lex("t.act", []byte(bad)); err == nil || err.Code != "parse_error" || err.Fix == "" {
			t.Fatalf("%q: want parse_error with fix, got %v", bad, err)
		}
	}
}

func TestLexNewlinesInParens(t *testing.T) {
	wantKinds(t, "f(1,\n2\n)\nx", Ident, LParen, Int, Comma, Int, RParen, Newline, Ident, Newline, EOF)
	wantKinds(t, "[1\n,2]", LBrack, Int, Comma, Int, RBrack, Newline, EOF)
	wantKinds(t, "{\na\n}", LBrace, Newline, Ident, Newline, RBrace, Newline, EOF)
	// a brace inside parens keeps its newlines
	wantKinds(t, "f({\na\n})", Ident, LParen, LBrace, Newline, Ident, Newline, RBrace, RParen, Newline, EOF)
	// no operator continuation
	wantKinds(t, "a +\nb", Ident, Plus, Newline, Ident, Newline, EOF)
	// blank lines and leading newlines collapse
	wantKinds(t, "\n\na\n\n\nb\n\n", Ident, Newline, Ident, Newline, EOF)
	wantKinds(t, "", EOF)
}

func TestLexCRLF(t *testing.T) {
	src := "let a = \"\"\"x\ny\"\"\"\n// c\nf(1,\n2)\nb +\nc\n"
	crlf := "let a = \"\"\"x\r\ny\"\"\"\r\n// c\r\nf(1,\r\n2)\r\nb +\r\nc\r\n"
	if !reflect.DeepEqual(lex(t, src), lex(t, crlf)) {
		t.Fatalf("CRLF tokens differ:\n%v\n%v", lex(t, src), lex(t, crlf))
	}
}

func TestLexComment(t *testing.T) {
	wantKinds(t, "a // x\n// whole line\nb", Ident, Newline, Ident, Newline, EOF)
	wantKinds(t, "a + // x\nb", Ident, Plus, Newline, Ident, Newline, EOF)
}

func TestLexUnicodeColumns(t *testing.T) {
	toks := wantKinds(t, `"שלום" x`, Str, Ident, Newline, EOF)
	if toks[0].Text != "שלום" || toks[1].Pos.Col != 8 {
		t.Fatalf("text %q col %d", toks[0].Text, toks[1].Pos.Col)
	}
}

func TestLexError(t *testing.T) {
	_, err := Lex("t.act", []byte(`x = "abc`))
	if err == nil {
		t.Fatal("want error")
	}
	if err.Code != "parse_error" || err.Where != "t.act:1:5" || err.Fix == "" {
		t.Fatalf("got %+v", err)
	}
	for _, bad := range []string{"\"abc\ndef\"", `"""abc`, `"a {f("x") b"`, "a ! b", "a @ b", "שלום"} {
		if _, err := Lex("t.act", []byte(bad)); err == nil || err.Code != "parse_error" || err.Fix == "" {
			t.Fatalf("%q: want parse_error with fix, got %v", bad, err)
		}
	}
}

func TestLexBOM(t *testing.T) {
	toks, err := Lex("t.act", []byte("\xEF\xBB\xBFlet x = 1"))
	if err != nil {
		t.Fatal(err)
	}
	if got := kinds(toks); !reflect.DeepEqual(got, []Kind{Ident, Ident, Assign, Int, Newline, EOF}) || toks[0].Pos.Col != 1 {
		t.Fatalf("got %v col %d", got, toks[0].Pos.Col)
	}
}
