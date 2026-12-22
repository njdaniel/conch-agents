# Identity design prototype

Disposable code behind the [M] figures in [identity.md](../../../docs/design/identity.md). It is not library code and has its own `go.mod`.

**What it covers:** the structural parsing rules (size, UTF-8, duplicate and non-lower-case keys, unknown fields, depth, trailing data, hidden characters), a hash, and rendering of the persona text. **What it doesn't:** key-pattern checks, capability names, the application's prompt, a model, or any test of authority.

**Run**

```sh
GOTOOLCHAIN=local GOMAXPROCS=2 go test -v -bench . .
```

**Method.** `TestExamples` parses and renders the four profiles in `examples/` and counts characters. Token counts are characters ÷ 4, so they are estimates. `TestBad` feeds 9 malformed variants of one file and expects each to be refused. The benchmarks parse and render `personal-assistant.json`.

**Setup:** 2026-12-22, Go 1.24.5, Linux 7.0.11, Ryzen 7 7700X limited to 2 threads. The machine was busy (load average about 15 on 16 threads in the run below), so read the times as rough.

**Results over three runs:** parsing 48, 65 and 57 µs, 18 KB allocated; rendering 1.4, 2.2 and 1.0 µs. The last run:

```
=== RUN   TestExamples
    profile_test.go:22: examples/community-host.json file=872B prompt=358 chars 61 words ~90 tok reminder=37 chars sha256:c08079b1
    profile_test.go:22: examples/npc-kestrel-vane.json file=1008B prompt=463 chars 84 words ~116 tok reminder=46 chars sha256:ccf2e4be
    profile_test.go:22: examples/personal-assistant.json file=1207B prompt=529 chars 100 words ~133 tok reminder=50 chars sha256:b3e3de57
    profile_test.go:22: examples/project-helper.json file=842B prompt=278 chars 51 words ~70 tok reminder=43 chars sha256:5ec03f56
--- PASS: TestExamples (0.00s)
=== RUN   TestBad
--- PASS: TestBad (0.00s)
goos: linux
goarch: amd64
pkg: identityproto
cpu: AMD Ryzen 7 7700X 8-Core Processor             
BenchmarkParse
BenchmarkParse-2    	   20544	     56681 ns/op	   18362 B/op	     535 allocs/op
BenchmarkRender
BenchmarkRender-2   	 1381639	       974.3 ns/op	    1616 B/op	      18 allocs/op
PASS
ok
```
