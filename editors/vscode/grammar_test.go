package vscode_test

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/toxice/actum/internal/v1/lexer"
)

type packageManifest struct {
	Name        string            `json:"name"`
	DisplayName string            `json:"displayName"`
	Description string            `json:"description"`
	Version     string            `json:"version"`
	Publisher   string            `json:"publisher"`
	License     string            `json:"license"`
	Icon        string            `json:"icon"`
	Engines     map[string]string `json:"engines"`
	Categories  []string          `json:"categories"`
	Contributes struct {
		Languages []struct {
			ID            string   `json:"id"`
			Aliases       []string `json:"aliases"`
			Extensions    []string `json:"extensions"`
			Configuration string   `json:"configuration"`
		} `json:"languages"`
		Grammars []struct {
			Language  string `json:"language"`
			ScopeName string `json:"scopeName"`
			Path      string `json:"path"`
		} `json:"grammars"`
	} `json:"contributes"`
}

type langConfig struct {
	Comments struct {
		LineComment  string   `json:"lineComment"`
		BlockComment []string `json:"blockComment"`
	} `json:"comments"`
	Brackets         [][]string `json:"brackets"`
	AutoClosingPairs []struct {
		Open  string   `json:"open"`
		Close string   `json:"close"`
		NotIn []string `json:"notIn"`
	} `json:"autoClosingPairs"`
	SurroundingPairs [][]string `json:"surroundingPairs"`
	IndentationRules struct {
		IncreaseIndentPattern string `json:"increaseIndentPattern"`
		DecreaseIndentPattern string `json:"decreaseIndentPattern"`
	} `json:"indentationRules"`
	Folding struct {
		Markers struct {
			Start string `json:"start"`
			End   string `json:"end"`
		} `json:"markers"`
	} `json:"folding"`
	WordPattern string `json:"wordPattern"`
}

type tmGrammar struct {
	Name       string             `json:"name"`
	ScopeName  string             `json:"scopeName"`
	FileTypes  []string           `json:"fileTypes"`
	Patterns   []*tmRule          `json:"patterns"`
	Repository map[string]*tmRule `json:"repository"`
}

type tmCapture struct {
	Name     string    `json:"name"`
	Patterns []*tmRule `json:"patterns"`
}

type tmRule struct {
	Name          string               `json:"name"`
	Include       string               `json:"include"`
	Match         string               `json:"match"`
	Begin         string               `json:"begin"`
	End           string               `json:"end"`
	While         string               `json:"while"`
	Captures      map[string]tmCapture `json:"captures"`
	BeginCaptures map[string]tmCapture `json:"beginCaptures"`
	EndCaptures   map[string]tmCapture `json:"endCaptures"`
	Patterns      []*tmRule            `json:"patterns"`
}

func loadGrammar(t *testing.T) tmGrammar {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("syntaxes", "actum.tmLanguage.json"))
	if err != nil {
		t.Fatalf("read grammar: %v", err)
	}
	var g tmGrammar
	if err := json.Unmarshal(data, &g); err != nil {
		t.Fatalf("parse grammar JSON: %v", err)
	}
	return g
}

func TestManifest(t *testing.T) {
	data, err := os.ReadFile("package.json")
	if err != nil {
		t.Fatalf("read package.json: %v", err)
	}
	var m packageManifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("parse package.json: %v", err)
	}
	if m.Name != "actum" {
		t.Errorf("name = %q, want %q", m.Name, "actum")
	}
	if m.DisplayName != "Actum" {
		t.Errorf("displayName = %q, want %q", m.DisplayName, "Actum")
	}
	if m.Version == "" {
		t.Error("version must be set")
	}
	if m.Publisher != "toxice" {
		t.Errorf("publisher = %q, want %q", m.Publisher, "toxice")
	}
	if m.License != "MIT" {
		t.Errorf("license = %q, want %q", m.License, "MIT")
	}
	if m.Engines["vscode"] == "" {
		t.Error("engines.vscode must be set")
	}
	if !slices.Contains(m.Categories, "Programming Languages") {
		t.Errorf("categories = %v, want Programming Languages", m.Categories)
	}
	if m.Icon != "" {
		if _, err := os.Stat(m.Icon); err != nil {
			t.Errorf("icon file %q missing: %v", m.Icon, err)
		}
	}

	if len(m.Contributes.Languages) != 1 {
		t.Fatalf("languages count = %d, want 1", len(m.Contributes.Languages))
	}
	lang := m.Contributes.Languages[0]
	if lang.ID != "actum" {
		t.Errorf("language id = %q, want %q", lang.ID, "actum")
	}
	if !slices.Contains(lang.Extensions, ".act") {
		t.Errorf("extensions = %v, want .act", lang.Extensions)
	}
	if _, err := os.Stat(lang.Configuration); err != nil {
		t.Errorf("language configuration %q missing: %v", lang.Configuration, err)
	}

	if len(m.Contributes.Grammars) != 1 {
		t.Fatalf("grammars count = %d, want 1", len(m.Contributes.Grammars))
	}
	gr := m.Contributes.Grammars[0]
	if gr.Language != "actum" {
		t.Errorf("grammar language = %q, want %q", gr.Language, "actum")
	}
	if gr.ScopeName != "source.actum" {
		t.Errorf("grammar scopeName = %q, want %q", gr.ScopeName, "source.actum")
	}
	if _, err := os.Stat(gr.Path); err != nil {
		t.Errorf("grammar path %q missing: %v", gr.Path, err)
	}
}

func TestLanguageConfiguration(t *testing.T) {
	data, err := os.ReadFile("language-configuration.json")
	if err != nil {
		t.Fatalf("read language-configuration.json: %v", err)
	}
	var cfg langConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("parse language-configuration.json: %v", err)
	}
	if cfg.Comments.LineComment != "//" {
		t.Errorf("lineComment = %q, want %q", cfg.Comments.LineComment, "//")
	}
	if len(cfg.Comments.BlockComment) != 0 {
		t.Errorf("blockComment = %v, want empty (Actum has no block comments)", cfg.Comments.BlockComment)
	}

	wantBrackets := [][2]string{{"{", "}"}, {"[", "]"}, {"(", ")"}}
	for _, wb := range wantBrackets {
		found := false
		for _, b := range cfg.Brackets {
			if len(b) == 2 && b[0] == wb[0] && b[1] == wb[1] {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("brackets missing %v", wb)
		}
	}

	wantAutoClose := []string{"{", "[", "(", `"""`, `"`}
	for _, open := range wantAutoClose {
		found := false
		for _, p := range cfg.AutoClosingPairs {
			if p.Open == open {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("autoClosingPairs missing %q", open)
		}
	}

	if len(cfg.SurroundingPairs) == 0 {
		t.Error("surroundingPairs must not be empty")
	}
	if cfg.IndentationRules.IncreaseIndentPattern == "" || cfg.IndentationRules.DecreaseIndentPattern == "" {
		t.Error("indentationRules increaseIndentPattern and decreaseIndentPattern must be set")
	}
	if _, err := regexp.Compile(cfg.IndentationRules.DecreaseIndentPattern); err != nil {
		t.Errorf("decreaseIndentPattern invalid: %v", err)
	}
	if cfg.Folding.Markers.Start == "" || cfg.Folding.Markers.End == "" {
		t.Error("folding markers start and end must be set")
	}
	if _, err := regexp.Compile(cfg.Folding.Markers.Start); err != nil {
		t.Errorf("folding start marker invalid: %v", err)
	}
	if _, err := regexp.Compile(cfg.Folding.Markers.End); err != nil {
		t.Errorf("folding end marker invalid: %v", err)
	}
	if _, err := regexp.Compile(cfg.WordPattern); err != nil {
		t.Errorf("wordPattern invalid: %v", err)
	}
}

func walkRules(rules []*tmRule, visit func(path string, r *tmRule), prefix string) {
	for i, r := range rules {
		if r == nil {
			continue
		}
		p := prefix + "[" + strconv.Itoa(i) + "]"
		visit(p, r)
		walkRules(r.Patterns, visit, p+".patterns")
		for k, c := range r.Captures {
			walkRules(c.Patterns, visit, p+".captures["+k+"].patterns")
		}
		for k, c := range r.BeginCaptures {
			walkRules(c.Patterns, visit, p+".beginCaptures["+k+"].patterns")
		}
		for k, c := range r.EndCaptures {
			walkRules(c.Patterns, visit, p+".endCaptures["+k+"].patterns")
		}
	}
}

func walkGrammar(g tmGrammar, visit func(path string, r *tmRule)) {
	walkRules(g.Patterns, visit, "patterns")
	for name, r := range g.Repository {
		if r == nil {
			continue
		}
		p := "repository." + name
		visit(p, r)
		walkRules(r.Patterns, visit, p+".patterns")
		for k, c := range r.Captures {
			walkRules(c.Patterns, visit, p+".captures["+k+"].patterns")
		}
		for k, c := range r.BeginCaptures {
			walkRules(c.Patterns, visit, p+".beginCaptures["+k+"].patterns")
		}
		for k, c := range r.EndCaptures {
			walkRules(c.Patterns, visit, p+".endCaptures["+k+"].patterns")
		}
	}
}

func TestGrammarStructureAndIncludes(t *testing.T) {
	g := loadGrammar(t)
	if g.ScopeName != "source.actum" {
		t.Errorf("scopeName = %q, want %q", g.ScopeName, "source.actum")
	}
	if g.Name != "Actum" {
		t.Errorf("name = %q, want %q", g.Name, "Actum")
	}
	if !slices.Contains(g.FileTypes, "act") {
		t.Errorf("fileTypes = %v, want act", g.FileTypes)
	}
	if len(g.Patterns) == 0 {
		t.Fatal("top-level patterns must not be empty")
	}
	if len(g.Repository) == 0 {
		t.Fatal("repository must not be empty")
	}

	referenced := make(map[string]bool)
	walkGrammar(g, func(path string, r *tmRule) {
		if r.Include == "" {
			return
		}
		if r.Include == "$self" || r.Include == "$base" {
			return
		}
		if !strings.HasPrefix(r.Include, "#") {
			t.Errorf("%s: unexpected external include %q", path, r.Include)
			return
		}
		key := strings.TrimPrefix(r.Include, "#")
		if _, ok := g.Repository[key]; !ok {
			t.Errorf("%s: include %q references missing repository key %q", path, r.Include, key)
			return
		}
		referenced[key] = true
	})

	for key := range g.Repository {
		if !referenced[key] {
			t.Errorf("repository key %q is never referenced by any include", key)
		}
	}
}

func TestGrammarRegexesCompile(t *testing.T) {
	g := loadGrammar(t)

	checkCaptures := func(path, field string, re *regexp.Regexp, caps map[string]tmCapture) {
		for k := range caps {
			idx, err := strconv.Atoi(k)
			if err != nil {
				t.Errorf("%s.%s: non-integer capture key %q", path, field, k)
				continue
			}
			if idx < 0 || idx > re.NumSubexp() {
				t.Errorf("%s.%s: capture %d exceeds %d subexpressions", path, field, idx, re.NumSubexp())
			}
		}
	}

	count := 0
	walkGrammar(g, func(path string, r *tmRule) {
		if r.Match != "" {
			count++
			re, err := regexp.Compile(r.Match)
			if err != nil {
				t.Errorf("%s.match %q failed to compile: %v", path, r.Match, err)
			} else {
				checkCaptures(path, "captures", re, r.Captures)
			}
		}
		if r.Begin != "" {
			count++
			re, err := regexp.Compile(r.Begin)
			if err != nil {
				t.Errorf("%s.begin %q failed to compile: %v", path, r.Begin, err)
			} else {
				checkCaptures(path, "beginCaptures", re, r.BeginCaptures)
			}
		}
		if r.End != "" {
			count++
			re, err := regexp.Compile(r.End)
			if err != nil {
				t.Errorf("%s.end %q failed to compile: %v", path, r.End, err)
			} else {
				checkCaptures(path, "endCaptures", re, r.EndCaptures)
			}
		}
		if r.While != "" {
			count++
			if _, err := regexp.Compile(r.While); err != nil {
				t.Errorf("%s.while %q failed to compile: %v", path, r.While, err)
			}
		}
	})
	if count == 0 {
		t.Fatal("expected grammar to contain regex patterns")
	}
}

func extractLexerKeywords(t *testing.T) []string {
	t.Helper()
	tokenPath := filepath.Join("..", "..", "internal", "v1", "lexer", "token.go")
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, tokenPath, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", tokenPath, err)
	}
	var out []string
	ast.Inspect(file, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok || len(vs.Names) != 1 || vs.Names[0].Name != "keywords" {
			return true
		}
		if len(vs.Values) != 1 {
			return false
		}
		cl, ok := vs.Values[0].(*ast.CompositeLit)
		if !ok {
			return false
		}
		for _, elt := range cl.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			bl, ok := kv.Key.(*ast.BasicLit)
			if !ok || bl.Kind != token.STRING {
				continue
			}
			kw, err := strconv.Unquote(bl.Value)
			if err != nil {
				t.Fatalf("unquote keyword %s: %v", bl.Value, err)
			}
			out = append(out, kw)
		}
		return false
	})
	if len(out) == 0 {
		t.Fatalf("no keywords found in %s", tokenPath)
	}
	return out
}

func TestLexerKeywordsCovered(t *testing.T) {
	g := loadGrammar(t)
	kws := extractLexerKeywords(t)
	if len(kws) != 34 {
		t.Fatalf("expected 34 keywords in internal/lexer/token.go, found %d: %v", len(kws), kws)
	}

	eng := newTMEngine(t, g)
	for _, kw := range kws {
		toks := eng.tokenize(kw)
		matched := false
		for _, tok := range toks {
			if tok.text == kw && (strings.HasPrefix(tok.scope, "keyword.") ||
				strings.HasPrefix(tok.scope, "storage.") ||
				strings.HasPrefix(tok.scope, "constant.language.") ||
				strings.HasPrefix(tok.scope, "support.type.")) {
				matched = true
				break
			}
		}
		if !matched {
			t.Errorf("lexer keyword %q not highlighted by grammar (tokens: %+v)", kw, toks)
		}
	}

	// Verify contextual keywords in their syntactic contexts.
	contextual := []struct {
		line      string
		word      string
		wantScope string
	}{
		{`server tasks "Task tools" codemode`, "codemode", "keyword.other.modifier.actum"},
		{`mcp files = stdio "npx srv"`, "stdio", "keyword.other.mcp.actum"},
		{`mcp docs = http "https://x" auth DOCS_KEY`, "http", "keyword.other.mcp.actum"},
		{`mcp docs = http "https://x" auth DOCS_KEY`, "auth", "keyword.other.mcp.actum"},
		{`webhook "/orders" do save_order token HOOK_TOKEN`, "token", "keyword.other.webhook.actum"},
		{`allow net "api.example.com"`, "net", "keyword.other.capability.actum"},
		{`allow run "git"`, "run", "keyword.other.capability.actum"},
		{`allow read "./dir"`, "read", "keyword.other.capability.actum"},
		{`allow write "./dir"`, "write", "keyword.other.capability.actum"},
		{`allow mcp "files"`, "mcp", "keyword.other.capability.actum"},
		{`allow llm`, "llm", "keyword.other.capability.actum"},
		{`allow store`, "store", "keyword.other.capability.actum"},
	}
	for _, tc := range contextual {
		toks := eng.tokenize(tc.line)
		if !hasToken(toks, tc.word, tc.wantScope) {
			t.Errorf("line %q: expected (%q, %q), got %+v", tc.line, tc.word, tc.wantScope, toks)
		}
	}
}

func TestGrammarConstructMatching(t *testing.T) {
	g := loadGrammar(t)
	eng := newTMEngine(t, g)

	cases := []struct {
		name      string
		src       string
		word      string
		wantScope string
	}{
		{"line comment", `// hello world`, `// hello world`, "comment.line.double-slash.actum"},
		{"triple string", `let s = """multi` + "\n" + `line"""`, `"""`, "punctuation.definition.string.begin.actum"},
		{"valid escape n", `let s = "a\nb"`, `\n`, "constant.character.escape.actum"},
		{"valid escape t", `let s = "a\tb"`, `\t`, "constant.character.escape.actum"},
		{"valid escape quote", `let s = "a\"b"`, `\"`, "constant.character.escape.actum"},
		{"valid escape backslash", `let s = "a\\b"`, `\\`, "constant.character.escape.actum"},
		{"valid escape brace", `let s = "a\{b}"`, `\{`, "constant.character.escape.actum"},
		{"invalid escape", `let s = "a\qb"`, `\q`, "invalid.illegal.escape.actum"},
		{"string interpolation", `let s = "hi {name}"`, `{`, "punctuation.section.interpolation.begin.actum"},
		{"duration ms", `timeout 500ms`, `500ms`, "constant.numeric.duration.actum"},
		{"duration underscored", `timeout 1_000ms`, `1_000ms`, "constant.numeric.duration.actum"},
		{"duration s", `timeout 30s`, `30s`, "constant.numeric.duration.actum"},
		{"duration m", `every 5m do tick()`, `5m`, "constant.numeric.duration.actum"},
		{"duration h", `timeout 2h`, `2h`, "constant.numeric.duration.actum"},
		{"duration d", `timeout 1d`, `1d`, "constant.numeric.duration.actum"},
		{"float", `let x = 1_000.5_0`, `1_000.5_0`, "constant.numeric.float.actum"},
		{"int", `let x = 1_000`, `1_000`, "constant.numeric.integer.actum"},
		{"server decl name", `server tasks "Task tools"`, `tasks`, "entity.name.namespace.actum"},
		{"action decl name", `action add_task(title: str) -> Task`, `add_task`, "entity.name.function.action.actum"},
		{"fn decl name", `fn double(x: int) -> int`, `double`, "entity.name.function.actum"},
		{"type decl name", `type Task = {id: str}`, `Task`, "entity.name.type.actum"},
		{"secret decl name", `secret TODO_KEY`, `TODO_KEY`, "variable.other.constant.secret.actum"},
		{"mcp decl name", `mcp files = stdio "npx srv"`, `files`, "entity.name.namespace.actum"},
		{"builtin type str", `fn f(a: str) -> int`, `str`, "support.type.primitive.actum"},
		{"builtin type secret", `fn f(k: secret) -> str`, `secret`, "support.type.primitive.actum"},
		{"builtin type duration", `fn f(d: duration) -> bool`, `duration`, "support.type.primitive.actum"},
		{"builtin type list", `fn f() -> list<Row>`, `list`, "support.type.primitive.actum"},
		{"builtin type map", `fn f() -> map<any>`, `map`, "support.type.primitive.actum"},
		{"pascal type ref", `return x as Task`, `Task`, "entity.name.type.actum"},
		{"builtin module http", `http.get("https://x")`, `http`, "support.class.builtin.actum"},
		{"builtin module llm", `llm.ask("hi", as: Mood)`, `llm`, "support.class.builtin.actum"},
		{"builtin module fs", `fs.read("a.txt")`, `fs`, "support.class.builtin.actum"},
		{"builtin module store", `store.get("k", 0)`, `store`, "support.class.builtin.actum"},
		{"builtin module json", `json.parse(s)`, `json`, "support.class.builtin.actum"},
		{"builtin module time", `time.now()`, `time`, "support.class.builtin.actum"},
		{"builtin fn run", `run("git", ["status"])`, `run`, "support.function.builtin.actum"},
		{"builtin fn env", `env("HOME", "")`, `env`, "support.function.builtin.actum"},
		{"builtin fn log", `log("ok")`, `log`, "support.function.builtin.actum"},
		{"builtin fn par", `par(xs, (x) => x)`, `par`, "support.function.builtin.actum"},
		{"builtin fn uuid", `uuid()`, `uuid`, "support.function.builtin.actum"},
		{"builtin fn basic", `basic(USER, PASS)`, `basic`, "support.function.builtin.actum"},
		{"fail keyword", `fail("err", "msg")`, `fail`, "keyword.control.exception.actum"},
		{"named arg label", `http.post(url, body, auth: KEY)`, `auth`, "variable.parameter.actum"},
		{"named arg as", `llm.ask(p, as: Contact)`, `as`, "variable.parameter.actum"},
		{"function call", `add_task("x")`, `add_task`, "entity.name.function.call.actum"},
		{"method call", `r.out.trim()`, `trim`, "entity.name.function.method.actum"},
		{"null-safe method", `a?.split(",")`, `split`, "entity.name.function.method.actum"},
		{"property access", `r.out`, `out`, "variable.other.property.actum"},
		{"constant", `let x = BASE`, `BASE`, "variable.other.constant.actum"},
		{"op arrow", `fn f() -> str`, `->`, "keyword.operator.arrow.actum"},
		{"op fat arrow", `(x) => x + 1`, `=>`, "storage.type.function.arrow.actum"},
		{"op pipe", `a |> f()`, `|>`, "keyword.operator.pipe.actum"},
		{"op coalesce", `a ?? b`, `??`, "keyword.operator.coalesce.actum"},
		{"op comparison", `a == b`, `==`, "keyword.operator.comparison.actum"},
		{"op union", `type S = "a" | "b"`, `|`, "keyword.operator.union.actum"},
		{"op optional", `type R = {a: str?}`, `?`, "keyword.operator.optional.actum"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			toks, finalDepth := eng.tokenizeWithState(tc.src)
			if finalDepth != 0 {
				t.Errorf("unclosed scope stack at EOF (depth %d) for %q", finalDepth, tc.src)
			}
			if !hasToken(toks, tc.word, tc.wantScope) {
				t.Errorf("src %q: want (%q, %q), got %+v", tc.src, tc.word, tc.wantScope, toks)
			}
		})
	}

	// Nested braces and nested strings inside string interpolation must balance cleanly.
	nestedCases := []string{
		`let s = "val: { {a: 1, b: 2}.a }"`,
		`let s = "nested: { greet("hi {name}") }"`,
		"let s = \"\"\"multi\n{ items.map((x) => { return \"{x}\" }) }\nend\"\"\"",
		`let s = "literal \{not_interp} and {real_interp}"`,
	}
	for _, src := range nestedCases {
		toks, finalDepth := eng.tokenizeWithState(src)
		if finalDepth != 0 {
			t.Errorf("nested interpolation %q left unclosed scope stack (depth %d)", src, finalDepth)
		}
		for _, tok := range toks {
			if tok.scope == "invalid.illegal.escape.actum" {
				t.Errorf("unexpected invalid escape in %q: %+v", src, tok)
			}
		}
	}
}

func TestExamplesTokenizeCleanly(t *testing.T) {
	g := loadGrammar(t)
	eng := newTMEngine(t, g)

	files, err := filepath.Glob(filepath.Join("..", "..", "internal", "v1", "testdata", "examples", "*.act"))
	if err != nil {
		t.Fatalf("glob examples: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no example .act files found")
	}

	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatalf("read %s: %v", file, err)
			}
			if _, lerr := lexer.Lex(file, raw); lerr != nil {
				t.Fatalf("lexer failed on %s: %v", file, lerr)
			}
			toks, finalDepth := eng.tokenizeWithState(string(raw))
			if finalDepth != 0 {
				t.Errorf("%s: TextMate stack did not return to root at EOF (depth=%d)", file, finalDepth)
			}
			if len(toks) == 0 {
				t.Errorf("%s: produced no highlighted tokens", file)
			}
			for _, tok := range toks {
				if tok.scope == "invalid.illegal.escape.actum" {
					t.Errorf("%s: unexpected invalid escape token %q", file, tok.text)
				}
			}
		})
	}
}

// --- Minimal faithful TextMate line tokenizer for RE2-compatible grammars ---

type tmToken struct {
	text  string
	scope string
}

type tmEngine struct {
	grammar tmGrammar
	reCache map[string]*regexp.Regexp
}

func newTMEngine(t *testing.T, g tmGrammar) *tmEngine {
	t.Helper()
	e := &tmEngine{
		grammar: g,
		reCache: make(map[string]*regexp.Regexp),
	}
	walkGrammar(g, func(path string, r *tmRule) {
		for _, pat := range []string{r.Match, r.Begin, r.End, r.While} {
			if pat == "" {
				continue
			}
			if _, ok := e.reCache[pat]; !ok {
				re, err := regexp.Compile(pat)
				if err != nil {
					t.Fatalf("compile %s (%q): %v", path, pat, err)
				}
				e.reCache[pat] = re
			}
		}
	})
	return e
}

type tmFrame struct {
	rule  *tmRule
	endRe *regexp.Regexp
}

func (e *tmEngine) tokenize(src string) []tmToken {
	toks, _ := e.tokenizeWithState(src)
	return toks
}

func (e *tmEngine) tokenizeWithState(src string) ([]tmToken, int) {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	lines := strings.Split(src, "\n")

	var stack []tmFrame
	var out []tmToken

	for _, line := range lines {
		pos := 0
		for pos <= len(line) {
			var rules []*tmRule
			var endRe *regexp.Regexp
			var endRule *tmRule
			if len(stack) == 0 {
				rules = e.grammar.Patterns
			} else {
				top := stack[len(stack)-1]
				rules = top.rule.Patterns
				endRe = top.endRe
				endRule = top.rule
			}

			// Find earliest match among active rules and (if in a frame) the frame's end pattern.
			bestStart := len(line) + 1
			bestEnd := -1
			var bestIdx []int
			var bestRule *tmRule
			isEnd := false

			if endRe != nil {
				if idx := e.findFrom(endRule.End, endRe, line, pos); idx != nil {
					bestStart, bestEnd, bestIdx, isEnd = idx[0], idx[1], idx, true
				}
			}

			e.searchRules(rules, line, pos, &bestStart, &bestEnd, &bestIdx, &bestRule, &isEnd, 0)

			if bestStart > len(line) {
				break
			}

			if isEnd {
				emitCaptures(&out, line, bestIdx, endRule.EndCaptures, endRule.Name)
				stack = stack[:len(stack)-1]
				if bestEnd == pos && bestStart == len(line) {
					// Zero-width $ end match at EOL; stay at EOL to unwind any outer EOL-ended frames.
					if len(stack) == 0 {
						break
					}
					continue
				}
				pos = bestEnd
				continue
			}

			if bestRule.Begin != "" {
				emitCaptures(&out, line, bestIdx, bestRule.BeginCaptures, bestRule.Name)
				stack = append(stack, tmFrame{
					rule:  bestRule,
					endRe: e.reCache[bestRule.End],
				})
				if bestEnd == pos {
					pos++
				} else {
					pos = bestEnd
				}
				continue
			}

			emitCaptures(&out, line, bestIdx, bestRule.Captures, bestRule.Name)
			if bestEnd == pos {
				pos++
			} else {
				pos = bestEnd
			}
		}
	}

	return out, len(stack)
}

func (e *tmEngine) searchRules(
	rules []*tmRule,
	line string,
	pos int,
	bestStart, bestEnd *int,
	bestIdx *[]int,
	bestRule **tmRule,
	isEnd *bool,
	depth int,
) {
	if depth > 20 {
		return
	}
	for _, r := range rules {
		if r == nil {
			continue
		}
		if r.Include != "" {
			var sub []*tmRule
			if r.Include == "$self" || r.Include == "$base" {
				sub = e.grammar.Patterns
			} else if strings.HasPrefix(r.Include, "#") {
				target := e.grammar.Repository[strings.TrimPrefix(r.Include, "#")]
				if target != nil {
					if target.Match != "" || target.Begin != "" {
						sub = []*tmRule{target}
					} else {
						sub = target.Patterns
					}
				}
			}
			e.searchRules(sub, line, pos, bestStart, bestEnd, bestIdx, bestRule, isEnd, depth+1)
			continue
		}
		pat := r.Match
		if pat == "" {
			pat = r.Begin
		}
		if pat == "" {
			e.searchRules(r.Patterns, line, pos, bestStart, bestEnd, bestIdx, bestRule, isEnd, depth+1)
			continue
		}
		idx := e.findFrom(pat, e.reCache[pat], line, pos)
		if idx == nil {
			continue
		}
		if idx[0] < *bestStart {
			*bestStart = idx[0]
			*bestEnd = idx[1]
			*bestIdx = idx
			*bestRule = r
			*isEnd = false
		}
	}
}

func isWordByte(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func (e *tmEngine) findFrom(pat string, re *regexp.Regexp, line string, pos int) []int {
	if pos > len(line) {
		return nil
	}
	if strings.HasPrefix(pat, "^") && pos > 0 {
		return nil
	}
	sub := line[pos:]
	idx := re.FindStringSubmatchIndex(sub)
	if idx == nil {
		return nil
	}
	// Guard against false \b match at slice boundary when pos > 0 sits inside a word.
	if idx[0] == 0 && pos > 0 && strings.HasPrefix(pat, `\b`) && pos < len(line) && isWordByte(line[pos-1]) && isWordByte(line[pos]) {
		return nil
	}
	shifted := make([]int, len(idx))
	for i, v := range idx {
		if v >= 0 {
			shifted[i] = v + pos
		} else {
			shifted[i] = -1
		}
	}
	return shifted
}

func emitCaptures(out *[]tmToken, line string, idx []int, caps map[string]tmCapture, fallbackScope string) {
	if len(caps) > 0 {
		emitted := false
		for g := 0; g*2+1 < len(idx); g++ {
			c, ok := caps[strconv.Itoa(g)]
			if !ok || c.Name == "" {
				continue
			}
			s, e := idx[g*2], idx[g*2+1]
			if s >= 0 && e > s {
				*out = append(*out, tmToken{text: line[s:e], scope: c.Name})
				emitted = true
			}
		}
		if emitted {
			return
		}
	}
	if fallbackScope != "" && idx[0] >= 0 && idx[1] > idx[0] {
		*out = append(*out, tmToken{text: line[idx[0]:idx[1]], scope: fallbackScope})
	}
}

func hasToken(toks []tmToken, text, scope string) bool {
	for _, tok := range toks {
		if tok.text == text && tok.scope == scope {
			return true
		}
	}
	return false
}
