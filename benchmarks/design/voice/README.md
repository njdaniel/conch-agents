# Voice: cgo-free media checks

Disposable measurements behind [the voice design](../../../docs/design/voice.md) (§3.2). **Not a starting point for production code.** This folder is its own Go module, so the library never depends on it.

It answers two questions: do the LiveKit SDK and Pion link without cgo, and what does pure-Go Opus cost?

## Run it

Needs Go 1.27.0 (fetched by itself) and network access for modules on the first run.

```sh
export CGO_ENABLED=0 GOMAXPROCS=2
go build -trimpath -buildvcs=false -ldflags='-s -w' -o /tmp/voice-livekit ./cmd/livekit
go build -trimpath -buildvcs=false -ldflags='-s -w' -o /tmp/voice-pion ./cmd/pion
go version -m /tmp/voice-livekit | grep -c '^[[:space:]]dep'
go test -run '^$' -bench . -benchtime 1s -count 5 -cpu 1
```

To see the helper fail, add a program that imports `github.com/livekit/server-sdk-go/v2/pkg/media`, run `go mod tidy`, and build it with `CGO_ENABLED=0`.

## Method

- The two programs only prove that the packages link. They are never connected to a server.
- The codec test makes 5 s of speech-like sound with a fixed seed: a gliding 150 Hz voice with harmonics, a 4 Hz envelope and noise. No recording is used.
- It encodes 20 ms mono frames at 48 kHz and 32 kbit/s with `pion/opus`, and decodes the same packets. All are CELT packets. SILK and hybrid packets, which real clients may send, are not tested.

## Results

AMD Ryzen 7 7700X, Linux 7.0.11, Go 1.27.0, one core, 2026-12-22. The machine was busy: load average 16.5 on 16 threads.

| Check | Result |
|---|---|
| `cmd/livekit` (server-sdk-go v2.20.1) | Static, 21,934,240 bytes, 71 modules |
| `cmd/pion` (webrtc v4.2.30) | Static, 7,913,632 bytes, 22 modules |
| `pkg/media` helper | **Fails**: `livekit/media-sdk@v0.1.1/opus: build constraints exclude all Go files` |

Nanoseconds for each 20 ms frame, no allocations:

| Run | Encode | Decode |
|---|---|---|
| This version, five counts of 1 s | 90,239 / 87,850 / 82,441 / 83,101 / 81,270 | 17,462 / 17,325 / 17,417 / 17,210 / 17,350 |
| Earlier, five counts of 2 s, load not recorded | 89,693 / 82,975 / 85,535 / 88,964 / 82,331 | 20,655 / 23,547 / 20,214 / 21,706 / 25,527 |
| Earlier, one count of 3 s, load not recorded | 85,259 | 19,326 |

Encoding costs about 0.45% of a core for each voice, and decoding about 0.13% at most.
