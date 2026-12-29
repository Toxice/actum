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

	"github.com/toxice/ostio-cli/internal/lexer"
	"github.com/toxice/ostio-cli/internal/steps"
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
			Icon          struct {
				Light string `json:"light"`
				Dark  string `json:"dark"`
			} `json:"icon"`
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
	data, err := os.ReadFile(filepath.Join("syntaxes", "ostio.tmLanguage.json"))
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
	if m.Name != "ostio" {
		t.Errorf("name = %q, want %q", m.Name, "ostio")
	}
	if m.DisplayName != "Ostio" {
		t.Errorf("displayName = %q, want %q", m.DisplayName, "Ostio")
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
	if lang.ID != "ostio" {
		t.Errorf("language id = %q, want %q", lang.ID, "ostio")
	}
	if !slices.Contains(lang.Extensions, ".act") {
		t.Errorf("extensions = %v, want .act", lang.Extensions)
	}
	if _, err := os.Stat(lang.Configuration); err != nil {
		t.Errorf("language configuration %q missing: %v", lang.Configuration, err)
	}
	if lang.Icon.Light == "" || lang.Icon.Dark == "" {
		t.Fatalf("language icon light and dark must be set, got %+v", lang.Icon)
	}
	for _, p := range []string{lang.Icon.Light, lang.Icon.Dark} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("language icon %q missing: %v", p, err)
		}
	}
	wantIcon, err := os.ReadFile(filepath.Join("..", "..", "docs", "icon-small.svg"))
	if err != nil {
		t.Fatalf("read docs/icon-small.svg: %v", err)
	}
	for _, p := range []string{lang.Icon.Light, lang.Icon.Dark} {
		gotIcon, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if strings.ReplaceAll(string(gotIcon), "\r\n", "\n") != strings.ReplaceAll(string(wantIcon), "\r\n", "\n") {
			t.Errorf("language icon %q differs from docs/icon-small.svg (after CRLF->LF)", p)
		}
	}

	if len(m.Contributes.Grammars) != 1 {
		t.Fatalf("grammars count = %d, want 1", len(m.Contributes.Grammars))
	}
	gr := m.Contributes.Grammars[0]
	if gr.Language != "ostio" {
		t.Errorf("grammar language = %q, want %q", gr.Language, "ostio")
	}
	if gr.ScopeName != "source.ostio" {
		t.Errorf("grammar scopeName = %q, want %q", gr.ScopeName, "source.ostio")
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
		t.Errorf("blockComment = %v, want empty (Ostio has no block comments)", cfg.Comments.BlockComment)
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
	if g.ScopeName != "source.ostio" {
		t.Errorf("scopeName = %q, want %q", g.ScopeName, "source.ostio")
	}
	if g.Name != "Ostio" {
		t.Errorf("name = %q, want %q", g.Name, "Ostio")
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

// parserBlockWords reads the parser's list of top-level blocks, so a new block word fails these tests.
func parserBlockWords(t *testing.T) []string {
	t.Helper()
	path := filepath.Join("..", "..", "internal", "parser", "block.go")
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	var out []string
	ast.Inspect(file, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok || len(vs.Names) != 1 || vs.Names[0].Name != "blockWords" || len(vs.Values) != 1 {
			return true
		}
		for _, elt := range vs.Values[0].(*ast.CompositeLit).Elts {
			w, err := strconv.Unquote(elt.(*ast.BasicLit).Value)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, w)
		}
		return false
	})
	if len(out) == 0 {
		t.Fatalf("no blockWords in %s", path)
	}
	return out
}

// check tokenizes src and wants word to carry scope.
func check(t *testing.T, eng *tmEngine, src, word, scope string) {
	t.Helper()
	toks, depth := eng.tokenizeWithState(src)
	if depth != 0 {
		t.Errorf("unclosed scope stack (depth %d) for %q", depth, src)
	}
	if !hasToken(toks, word, scope) {
		t.Errorf("src %q: want (%q, %q), got %+v", src, word, scope, toks)
	}
}

func TestStepsCovered(t *testing.T) {
	eng := newTMEngine(t, loadGrammar(t))
	kinds := map[steps.Kind]string{
		steps.Effect:   "support.function.effect.ostio",
		steps.Decision: "support.function.decision.ostio",
		steps.Pure:     "support.function.pure.ostio",
		steps.Option:   "support.function.option.ostio",
	}
	for kind, scope := range kinds {
		names := steps.Names(kind)
		if len(names) == 0 {
			t.Fatalf("no steps of kind %d", kind)
		}
		for _, n := range names {
			check(t, eng, "    _."+n+"(x)", n, scope)
			check(t, eng, "  do { "+n+"(x) }", n, scope)
			check(t, eng, `  "n={x.`+n+`()}"`, n, scope)
		}
	}
}

func TestBlocksCovered(t *testing.T) {
	eng := newTMEngine(t, loadGrammar(t))
	block := func(w string) string { return "keyword.declaration." + w + ".ostio" }
	for _, w := range parserBlockWords(t) {
		line := w + ` "x" { }`
		switch w {
		case "secret", "setting":
			line = w + " NAME"
		case "type":
			line = w + " Row = {id: str}"
		}
		check(t, eng, line, w, block(w))
		check(t, eng, "  "+line, w, block(w))
		// The same word as a field, a path, an argument name or an attribute is not a block.
		for _, not := range []string{"    " + w + `: str "d"`, "    _." + w, "    {a: 1, " + w + ": 2}", "    input." + w + ` == "x"`, "  " + w + " = 1"} {
			toks := eng.tokenize(not)
			if hasToken(toks, w, block(w)) {
				t.Errorf("%q: %s is highlighted as a block: %+v", not, w, toks)
			}
		}
	}
}

func TestKeywordsCovered(t *testing.T) {
	eng := newTMEngine(t, loadGrammar(t))
	for _, kw := range []string{"and", "or", "not", "true", "false", "null"} {
		if toks, err := lexer.Lex("k", []byte(kw)); err != nil || toks[0].Kind == lexer.Ident {
			t.Fatalf("%s is not a lexer keyword", kw)
		}
		scope := "keyword.operator.logical.ostio"
		switch kw {
		case "true", "false":
			scope = "constant.language.boolean.ostio"
		case "null":
			scope = "constant.language.null.ostio"
		}
		check(t, eng, "a "+kw+" (b)", kw, scope)
	}
}

func TestGrammarConstructMatching(t *testing.T) {
	eng := newTMEngine(t, loadGrammar(t))
	const (
		kwTest = "keyword.other.test.ostio"
		attr   = "variable.other.attribute.ostio"
		str    = "string.quoted.double.ostio"
		effect = "support.function.effect.ostio"
		typ    = "support.type.primitive.ostio"
	)
	cases := []struct{ src, word, scope string }{
		{`// hello world`, `// hello world`, "comment.line.double-slash.ostio"},
		{`x = """multi` + "\n" + `line"""`, `"""`, "punctuation.definition.string.begin.ostio"},
		{`"a\nb"`, `\n`, "constant.character.escape.ostio"},
		{`"a\tb"`, `\t`, "constant.character.escape.ostio"},
		{`"a\"b"`, `\"`, "constant.character.escape.ostio"},
		{`"a\\b"`, `\\`, "constant.character.escape.ostio"},
		{`"a\{b}"`, `\{`, "constant.character.escape.ostio"},
		{`"a\qb"`, `\q`, "invalid.illegal.escape.ostio"},
		// interpolation
		{`"hi {input.name}"`, `{`, "punctuation.section.interpolation.begin.ostio"},
		{`"hi {input.name}"`, `}`, "punctuation.section.interpolation.end.ostio"},
		{`"hi {input.name}"`, `input`, "variable.language.ostio"},
		{`"hi {input.name}"`, `name`, "variable.other.property.ostio"},
		{`"n={items.len()}"`, `len`, "support.function.pure.ostio"},
		// durations and numbers
		{`timeout = 500ms`, `500ms`, "constant.numeric.duration.ostio"},
		{`.timeout(1_000ms)`, `1_000ms`, "constant.numeric.duration.ostio"},
		{`.timeout(30s)`, `30s`, "constant.numeric.duration.ostio"},
		{`every = 5m`, `5m`, "constant.numeric.duration.ostio"},
		{`.timeout(2h)`, `2h`, "constant.numeric.duration.ostio"},
		{`.timeout(1d)`, `1d`, "constant.numeric.duration.ostio"},
		{`1_000.5_0`, `1_000.5_0`, "constant.numeric.float.ostio"},
		{`1_000`, `1_000`, "constant.numeric.integer.ostio"},
		// types
		{`x: str`, `str`, typ},
		{`x: int`, `int`, typ},
		{`x: float`, `float`, typ},
		{`x: bool`, `bool`, typ},
		{`x: any`, `any`, typ},
		{`output = list<Row>`, `list`, typ},
		{`output = map<any>`, `map`, typ},
		{`output = list<Row>`, `Row`, "entity.name.type.ostio"},
		{`type Task = {id: str}`, `Task`, "entity.name.type.ostio"},
		{`type S = "a" | "b"`, `|`, "keyword.operator.union.ostio"},
		{`type R = {a: str?}`, `?`, "keyword.operator.optional.ostio"},
		// mock targets
		{`  mock GET "api.github.com/repos/*" = {a: 1}`, `mock`, kwTest},
		{`  mock GET "api.github.com/repos/*" = {a: 1}`, `GET`, effect},
		{`  mock TOOL "files/read_file" = "x"`, `TOOL`, effect},
		{`  mock LLM = "b"`, `LLM`, effect},
		{`  mock NOW = "2026-01-01T09:00:00Z"`, `NOW`, effect},
		{`  mock UUID = ["a"]`, `UUID`, effect},
		{`  mock KV "tasks" fails "internal_error"`, `fails`, kwTest},
		{`  mock secret API_KEY = "t"`, `secret`, kwTest},
		{`  mock secret API_KEY = "t"`, `API_KEY`, "variable.other.constant.secret.ostio"},
		{`  mock setting SKU = "s"`, `setting`, kwTest},
		{`  call add_task(title: "x")`, `call`, kwTest},
		{`  expect add_task(title: " ") fails "empty_title"`, `expect`, kwTest},
		{`  expect add_task(title: " ") fails "empty_title"`, `fails`, kwTest},
		// declarations and attributes
		{`action "add_task" {`, `"add_task"`, str},
		{`secret TODO_KEY`, `TODO_KEY`, "variable.other.constant.secret.ostio"},
		{`setting WATCH_SKU = "sku-1"`, `WATCH_SKU`, "variable.other.constant.ostio"},
		{`  description = "Add a task"`, `description`, attr},
		{`  codemode = true`, `codemode`, attr},
		{`api "gh" { base = "https://api.github.com", auth = TOKEN }`, `auth`, attr},
		{`  output = Task`, `output`, "keyword.other.section.ostio"},
		{`  input {`, `input`, "keyword.other.section.ostio"},
		{`  output {`, `output`, "keyword.other.section.ostio"},
		{`  do { 1 }`, `do`, "keyword.other.section.ostio"},
		{`  a2a {`, `a2a`, "keyword.other.section.ostio"},
		{`  allow { net = ["x"] }`, `allow`, "keyword.other.section.ostio"},
		// expressions
		{`title: str "Title"`, `title`, "variable.parameter.ostio"},
		{`add_task(title: "x")`, `add_task`, "entity.name.function.call.ostio"},
		{`.auth(basic(U, P))`, `basic`, "support.function.builtin.ostio"},
		{`task.id`, `id`, "variable.other.property.ostio"},
		{`.when(_ == "", x)`, `_`, "variable.language.ostio"},
		{`{from: caller}`, `caller`, "variable.language.ostio"},
		{`input.caller`, `caller`, "variable.other.property.ostio"},
		{`a == b`, `==`, "keyword.operator.comparison.ostio"},
		{`a + b`, `+`, "keyword.operator.arithmetic.ostio"},
		{`auth = GITHUB_TOKEN`, `GITHUB_TOKEN`, "variable.other.constant.ostio"},
		{`llm "groq" { base = "https://h/v1", auth = GROQ_KEY }`, `llm`, "keyword.declaration.llm.ostio"},
		{`llm "groq" { base = "https://h/v1", auth = GROQ_KEY }`, `base`, attr},
		{`llm "groq" { base = "https://h/v1", auth = GROQ_KEY }`, `auth`, attr},
		{`llm "groq" { base = "https://h/v1", auth = GROQ_KEY }`, `GROQ_KEY`, "variable.other.constant.ostio"},
		{`server "s" { model = "openai/m" }`, `model`, attr},
		{`  actions = [ask, book]`, `actions`, attr},
		{`  turns   = 20`, `turns`, attr},
		// v2.1: raw strings, when blocks, arrows, uniform .field/.0 after calls
		{`r"^\d{4}$"`, `r"`, "punctuation.definition.string.begin.ostio"},
		{`r"""raw "quote" \x {not_interp}"""`, `r"""`, "punctuation.definition.string.begin.ostio"},
		{`when { _ == 1 => "one", else => "other" }`, `when`, "support.function.pure.ostio"},
		{`x.when { _ == 1 => "one" }`, `when`, "support.function.pure.ostio"},
		{`when { _ == 1 => "one", else => "other" }`, `=>`, "keyword.operator.arrow.ostio"},
		{`add_note(title: "x").id`, `id`, "variable.other.property.ostio"},
		{`list_prs(owner: "m").0.number`, `0`, "variable.other.property.ostio"},
		{`list_prs(owner: "m").0.number`, `number`, "variable.other.property.ostio"},
		// v2.1 Tier 2: let bindings and pure {expr} interpolation
		{`  let events = KV("events", [])`, `let`, "keyword.declaration.let.ostio"},
		{`"next={input.n + 1}"`, `+`, "keyword.operator.arithmetic.ostio"},
	}
	for _, tc := range cases {
		check(t, eng, tc.src, tc.word, tc.scope)
	}

	// Braces and quotes around interpolation balance cleanly.
	for _, src := range []string{
		`"json \{\"a\":1} and \{x} then {y}"`,
		`"\\d\{2}"`,
		"\"\"\"multi\n{a.b} \"quoted\"\nend\"\"\"",
		`{a: "{b}", c: [1]}`,
		`r"^\d{4}$"`,
		`r"""raw "quote" \x {not_interp}"""`,
	} {
		toks, depth := eng.tokenizeWithState(src)
		if depth != 0 {
			t.Errorf("%q left an unclosed scope (depth %d)", src, depth)
		}
		for _, tok := range toks {
			if tok.scope == "invalid.illegal.escape.ostio" {
				t.Errorf("unexpected invalid escape in %q: %+v", src, tok)
			}
		}
	}

	// Raw strings must never produce escape or interpolation tokens.
	for _, src := range []string{
		`r"^\d{4}$"`,
		`r"C:\Users\docs\"`,
		`r"""raw "quote" \x {not_interp}"""`,
	} {
		toks, depth := eng.tokenizeWithState(src)
		if depth != 0 {
			t.Errorf("raw %q left an unclosed scope (depth %d)", src, depth)
		}
		for _, tok := range toks {
			if tok.scope == "invalid.illegal.escape.ostio" ||
				tok.scope == "constant.character.escape.ostio" ||
				tok.scope == "punctuation.section.interpolation.begin.ostio" {
				t.Errorf("raw %q unexpectedly tokenized escape/interpolation: %+v", src, tok)
			}
		}
	}
}

func TestExamplesTokenizeCleanly(t *testing.T) {
	eng := newTMEngine(t, loadGrammar(t))
	for _, dir := range []string{filepath.Join("..", "..", "examples"), filepath.Join("..", "..", "evals", "expected")} {
		files, err := filepath.Glob(filepath.Join(dir, "*.act"))
		if err != nil || len(files) == 0 {
			t.Fatalf("no .act files in %s: %v", dir, err)
		}
		for _, file := range files {
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if _, lerr := lexer.Lex(file, raw); lerr != nil {
				t.Fatalf("lexer failed on %s: %v", file, lerr)
			}
			toks, depth := eng.tokenizeWithState(string(raw))
			if depth != 0 {
				t.Errorf("%s: the scope stack is not empty at EOF (depth=%d)", file, depth)
			}
			if len(toks) == 0 {
				t.Errorf("%s: nothing highlighted", file)
			}
			for _, tok := range toks {
				if tok.scope == "invalid.illegal.escape.ostio" {
					t.Errorf("%s: invalid escape %q", file, tok.text)
				}
			}
		}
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
