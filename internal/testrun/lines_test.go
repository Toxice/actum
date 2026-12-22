package testrun

import "testing"

// Design 5.10: the effects of a test line are answered by mocks, and READ sees what WRITE wrote (L9).
func TestEffectsInTestLines(t *testing.T) {
	wantAll(t, `
action "save" {
  description = "Write."
  output = str
  do { WRITE("./out.txt", "hello") }
}
test "read what was written" {
  mock WRITE "./out.txt"
  call save()
  expect READ("./out.txt") == "hello"
}
test "read, write and KV in a line" {
  mock WRITE "./b.txt"
  call WRITE("./b.txt", "x")
  expect READ("./b.txt") == "x"
  call then(1).SAVE("k")
  expect KV("k", 0) == 1
}
test "other effects are mocked too" {
  mock GET "api.x.com/a" = "got"
  mock RUN "git" = "v1"
  mock TOOL "m/t" = "tool"
  mock GRPC "pay.internal/p.S/M" = {ok: true}
  mock ASK "agent.example" = "hi"
  expect GET("https://api.x.com/a") == "got"
  expect RUN("git", []) == "v1"
  expect TOOL("m/t", {}) == "tool"
  expect GRPC("grpc://pay.internal:443/p.S/M", {}).get("ok") == true
  expect ASK("https://agent.example", "q") == "hi"
}
test "an effect with no mock" {
  expect GET("https://api.x.com/a") == "got"
}
mcp "m" { stdio = "x" }
`, map[string]string{
		"read what was written": "", "read, write and KV in a line": "", "other effects are mocked too": "",
		"an effect with no mock": "not_mocked",
	})
}

// mock secret X fails and mock setting X fails: using X raises that code (L10).
func TestSecretAndSettingMocksCanFail(t *testing.T) {
	wantAll(t, `
secret K
setting S = "default"
action "use_s" {
  description = "d"
  output = any
  do { S }
}
action "use_k" {
  description = "d"
  output = any
  do { GET("https://api.x.com/a").auth(K) }
}
test "secret" {
  mock secret K fails "no_key"
  expect use_k() fails "no_key"
}
test "setting" {
  mock setting S fails "no_setting"
  expect use_s() fails "no_setting"
}
`, map[string]string{"secret": "", "setting": ""})
}

// A program that never passed check gets errors, not panics.
func TestNoPanicWithoutCheck(t *testing.T) {
	wantAll(t, `
script "a" { do { GET() } }
script "b" { do { FAIL("err", "msg", hint: "x") } }
script "c" { do { input.then() } }
script "d" { do { GET("https://api.x.com/").timeout() } }
script "e" { do { when(true) } }
test "a" { expect a() fails "type_error" }
test "b" { expect b() fails "type_error" }
test "c" { expect c() fails "type_error" }
test "d" { expect d() fails "type_error" }
test "e" { expect e() fails "type_error" }
test "line" { expect GET() fails "type_error" }
`, map[string]string{"a": "", "b": "", "c": "", "d": "", "e": "", "line": ""})
}
