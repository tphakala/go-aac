# AGENTS.md

Orientation for coding agents and automated reviewers working on this repository. README.md is the short user-facing landing page; `doc/` holds the user documentation (usage in `doc/usage.md`, quality and validation in `doc/quality.md`, benchmark figures and the SIMD kernels in `doc/performance.md`). PROVENANCE.md records the upstream pin and the oracle build recipe. This file is the map for changing and reviewing the code.

## What this is

`github.com/tphakala/go-aac` (root package `aac`, streaming API in `pcm`) is a pure-Go AAC-LC encoder and decoder, ported from FFmpeg's native AAC encoder and fixed-point decoder at a pinned commit (`d09d5afc3aebede25d2d245ee23b75a47ea17c3a`). It is the AAC member of a family with go-wav, go-flac, go-opus and go-m4a, and it presents the same API shape as them. It aims to:

1. **Reproduce the C reference exactly.** The encoder is validated bit-for-bit against C harnesses and a pinned FFmpeg build; the decoder output is byte-identical to `ffmpeg -c:a aac_fixed`. PSNR alone cannot tell a correct port from a plausible one, so the differential gates are the definition of correct.
2. **Build anywhere Go builds.** No cgo and no external libraries in the published module. The default build uses SIMD kernels: generic primitives from `github.com/tphakala/simd`, plus Go assembly in this module for kernels that only make sense for AAC (see design rule 5). `-tags noasm` links none of it.
3. **Survive hostile input.** The decoder parses untrusted streams and never panics; failures are wrapped sentinels. Steady-state encode and decode are allocation-free per frame.

Packages:

| Package | Role |
|---|---|
| `aac` (root) | Low-level codec: `Encoder` (planar float32 frames in, raw access units out), ADTS header building, AudioSpecificConfig, `SIMDEnabled`, sentinel errors (`ErrInvalidAudio`, `ErrEncoderClosed`) |
| `pcm` | The API callers use: `Config`, `Encoder` (ADTS to an `io.Writer`), `FrameEncoder` (raw access units to a callback for muxing), `Decoder`, `FrameDecoder` (`NewADTSDecoder`, `NewRawDecoder`), `EncodeInterleaved[Context]`, `DecodeInterleaved[Limit]`, `ParseASC`, `ErrDecodeLimit` |
| `internal/enc` | Encoder frame pipeline: buffering, window switching, MDCT, psy, tools, rate control, bitstream |
| `internal/coder` | Quantizer searches (NMR, twoloop, fast), codebook trellis, TNS, PNS, stereo tools |
| `internal/psy` | Psychoacoustic model (LAME block switching, 3GPP threshold analysis, bit reservoir) |
| `internal/dec` | Fixed-point AAC-LC decoder: ADTS and ASC parsing, symbol decode, dequant, IMDCT, reconstruction |
| `internal/dsp`, `internal/mdct`, `internal/tx`, `internal/fdsp`, `internal/window`, `internal/vlc`, `internal/bits`, `internal/tables` | Kernels, transforms, windows, VLC tables, bit I/O, generated codec tables |
| `internal/fmath` | The only per-frame home of float `math` calls; architecture-deterministic transcendentals |
| `internal/simdbuild` | `Enabled` constant, split by the `noasm` build tag |
| `internal/oracletest`, `internal/quality` | Oracle scaffolding for tests; objective quality metrics behind `tools/quality` |
| `tools` | C diff harnesses (`cdump`, `cquant`, `cpsy`, `cnmr`, `ctns`, `ctwoloop`, `cdec`, `cdec2`, ...), `gentables`, `quality`, `wav2aac` |
| `rules` | gocritic ruleguard matchers (build tag `ruleguard`, lint-only) |

Non-goals: HE-AAC (SBR/PS, rejected with `ErrUnsupportedSBR` and `ErrUnsupportedPS`), xHE-AAC, LATM, ER/LD/ELD profiles, 960-sample frames, multichannel beyond stereo, VBR, MP4 muxing (that is go-m4a). The encoder is restricted to 44.1 and 48 kHz, mono and stereo.

### API stability

The exported API of `aac` and `pcm` is the contract. Do not change a signature, remove a symbol or change documented behaviour without calling it out as a breaking change (`feat(pcm)!:` or `fix(pcm)!:`). The `pcm` API is deliberately aligned with go-flac and go-opus (`NewX`, flat `Config`, one-shot helpers, callback-style `FrameEncoder`); a change that breaks that alignment needs the siblings considered. There is no CHANGELOG file; releases are tags.

## Design rules you must not break

A change that violates one of these is wrong even if tests pass.

1. **The pinned FFmpeg commit is the specification.** Behaviour comes from `d09d5afc3a`, not from newer FFmpeg or from what sounds better. Ported functions carry a provenance comment naming the C origin (file and line at the pin). Keep it when editing, and keep the C-shaped style of the internal packages so they stay diffable against upstream. The encoder departs from the C on purpose in the places below, where the C truncates the stream, runs into undefined behaviour, codes audio a decoder cannot rebuild, buries a quiet channel in noise from the other one, or leaves a large part of the bitrate unused. Output for all other input stays that of the C, apart from the ordinary bands that `nmrMSPays` moves; do not add to the list without evidence of both.
   - `QuantizeAndEncodeBand` (`internal/coder/quantize.go`) writes every codeword of a band whose cost overflows.
   - `quant` and `FindMinBook` (same file) limit a quantized value before it is converted to int, so a very loud coefficient gets the largest escape and codebook 11 where the C's 32-bit int overflows.
   - `isEncodingErr` (`internal/coder/stereo_tools.go`) refuses an intensity phase whose downmix scale overflows, where the scalar band cost of the C indexes its tables with a NaN.
   - `SetSpecialBandScalefactors` (`internal/coder/utils.go`) limits an overflowed energy before it converts it to a scalefactor.
   - `nmrISDecodable` (`internal/enc/stereo.go`) keeps a band L/R where a decoder would lose or misplace the louder channel: the intensity carrier is below 2 of the fixed-point decoder's integer units, or the position is more than 60 steps from the previous one.
   - `nmrMSPays` (same file) keeps a band L/R where intensity stereo is not allowed (above its rate, or switched off) and mid/side has no coding gain, which is so for every pair more than 7.7 dB apart. This also moves a few bands of ordinary stereo (about 1% of those the C codes that way at 200 kbps).
   - `nmrIdleChannels` (`internal/enc/encoder.go`) gives the share of an idle channel to a busy one in the budget of `SearchForQuantizersNMR` (`internal/coder/nmr.go`), where the C leaves it unused (200 kbps next to a silent channel come out as 107). Idle means that the input channel has had no band above its threshold for more than 24 frames, or since the start of the stream. A channel that the stereo decision gives something to code keeps its share. The empty side channel of two identical channels is not covered.
   - `encodeFrameOrAttenuate` (`internal/enc/encoder.go`) attenuates the whole spectrum of a frame that peaks above 0.95 and on which the C rate loop would never exit, runs the loop once more, and keeps that attenuation for the rest of the stream. A frame on which the ABR loop of twoloop still does not converge, whatever its peak, is coded with the fast coder, and the next frame with twoloop again. A frame that does not converge there either, or in another coder, ends in the "cannot converge" error.
2. **Differential oracle gates are the proof.** Anything that changes encoded bytes, decoded samples, or a table must pass the C harness fixtures under `internal/*/testdata/` and the oracle tests against the pinned FFmpeg (`GOAAC_FFMPEG`, `GOAAC_REQUIRE_ORACLE=1`). Do not regenerate a fixture to make a test pass.
3. **The oracle recipe includes `-ffp-contract=off`.** The pin is the commit plus the configure flags (see PROVENANCE.md and `FFMPEG_CONFIGURE_FLAGS` in `ci.yml`). All committed C fixtures were generated contraction-off, so the port must not fuse multiply-adds. An explicit conversion around the product, `float32(a*b) + c` (or `float64(...)` in float64 code), is what stops the Go compiler fusing it, as in `internal/coder/stereo_tools.go`; a plain temporary (`t := a*b; t + c`) still fuses on arm64. `fma_guard_test.go` guards this. Do not remove such conversions as redundant.
4. **Bit-identical across architectures and builds.** The same input gives the same bytes on amd64 and arm64, with SIMD, with `-tags noasm`, and with `SIMD_DISABLE=all`. `TestEncoderArchDeterminism` pins SHA-256 goldens. Float `math` is fenced by the `depguard` rule: per-frame code imports `internal/fmath`, not `math`. The exemptions (`internal/fmath`, `window`, `mdct`, `tx`, `dsp/lpc.go`, `tables/cbrt_fixed.go`, `oracletest`, `quality`, `tools/`, tests) are listed in `.golangci.yaml`; do not widen them casually. The `internal/fmath/portable_*.go` files are vendored from the Go standard library and listed in PROVENANCE.md; keep them diffable.
5. **Scalar is canonical, SIMD must match it.** The scalar kernels are the reference; the SIMD kernels (NMR trellis step, NMR band cost curves, AbsPow34, QuantizeBands, peak scan, high-pass filter, MDCT butterfly stage, band cost, and in the decoder the inverse MDCT with the leaves of its FFT, the window overlap-add and the S16 packing) are gated bit-identical against them by equivalence tests and fuzz targets. Every change to a kernel is made in both halves of the `*_simd.go` / `*_noasm.go` pair, except the in-module assembly kernels, which are not such pairs (see below). No cgo, ever.
   Where a kernel lives is decided by whether anything but AAC could use it. A generic primitive (elementwise arithmetic, FIR taps, argmin rows, power-law quantization, an FFT butterfly stage) belongs in `github.com/tphakala/simd` and is called from here; do not write it as assembly in this module, even when go-aac is its only user. Only a kernel whose contract is shaped by AAC and that `simd` primitives cannot express in one pass may be Go assembly here (a gap in a generic primitive is closed in `simd`), today four: the cost-only band cost (`internal/coder/bandcost_*`), which walks the AAC codebook tables and the codebook 11 escape coding, the NMR band cost curves (`internal/coder/nmr_curve*`), which do the same for all scalefactor candidates of a band at once, one per vector lane, and the forward step of the NMR trellis (`internal/coder/nmr_trellis*`), which combines the scalefactor transition window, the node cost and the dead-state sentinel of `nmr_trellis_step_c` in one pass; composed from `simd` the node cost takes a pass of its own. The fourth is the inverse MDCT of the decoder (`internal/tx/imdct*`): the leaves (`fft8`, `fft16`) and the combine of the split-radix FFT, the gather with the pre-rotation, and the post-rotation run over the tables as `ff_tx_*` lays them out. It is not the generic "FFT butterfly stage" above, which is a radix-2 stage with one twiddle array per part (`f64.ButterflyComplexStage`). Such a kernel ships as `*_amd64.s` and `*_arm64.s` defining the Go-declared symbols, a per-architecture availability variable built from `github.com/tphakala/simd/cpu` (so `SIMD_DISABLE` masks it), an `*_other.go` fallback for `-tags noasm` and other architectures, the scalar loop kept as the reference, an equivalence test with pinned boundary cases, and a fuzz target in the smoke job. `TestAsmDispatch` checks that a kernel runs only behind a test of the CPU features its instructions need; it rejects `/* */` in an arm64 file, so comment a `WORD` in a macro as `WORD $0x... \ // SMULL ...`. Use VEX-encoded vector instructions only on amd64 (`POPCNT`, a scalar integer instruction, has no VEX form) and never a fused multiply-add.
   The band cost is not a `*_simd.go` / `*_noasm.go` pair: those two files hold only `BandCostIsSIMD`, and the logic is the scalar loop in `quantizeAndEncodeBandCost` (`internal/coder/quantize.go`) plus the two assembly files. A change to the scalar loop must be mirrored in both `bandcost_amd64.s` and `bandcost_arm64.s`. The kernel also recomputes the codebook 11 escape quantization inline, since the escape applies per group on the gathered codeword, so a change to `quant` or the escape coding reaches it as well. A change to the escape coding or the codebook tables also reaches `sectionBits` (`internal/coder/sectionbits.go`), which counts the bits of a band for every codebook at once, and `QuantizeAndEncodeBand`, which writes them.
   The trellis step is split the same way: `nmrTrellisFwdScalar` (`internal/coder/nmr_trellis.go`) and the two `nmr_trellis_*.s` files change together. The kernels read and write whole vectors past the candidate counts; the contract is on `nmrTrellisFwdAsm` (`nmr_trellis_asm.go`).
   The band cost curves are the scalar loops `curvePairsScalar` and `curveQuadsScalar` (`internal/coder/nmr_curve.go`) plus the two `nmr_curve_*.s` files, which change together; the over-read contract is on `curvePairsAsm` (`nmr_curve_asm.go`). They give the results of `quantizeAndEncodeBandCost` at lambda 1, which stays the reference of the equivalence test, so a change to the quantizer, the code lengths or the escape coding reaches the curves too. The NMR search costs bands only through them; the twoloop and fast searches, PNS and the stereo tools use the band cost.
   The inverse MDCT kernels replace `IMDCT.preRotate` and `IMDCT.postRotate` (`internal/tx/imdct.go`), and `fft8`, `fft16` and `srCombine` (`internal/tx/tx.go`). A change to one of those, to `cmul`, `transform`, `butterflies` or `fft4`, or to a table layout changes the two `imdct_*.s` files with it; the contracts are in `imdct_asm.go`.
6. **License constraint.** The code derives from LGPL FFmpeg and is `LGPL-2.1-or-later`; `LICENSE.golang` covers the vendored Go standard library derivations. Source files carry the `SPDX-License-Identifier: LGPL-2.1-or-later` header; new files must include it. Do not add code from a source with an incompatible license, and do not suggest relicensing. FFmpeg's `aac` and `libfdk_aac` are used only as black-box binaries by the quality harness.
7. **The decoder is total.** Malformed input returns a typed error (`ErrCorruptStream`, `ErrUnsupported`, `ErrUnsupportedSBR`, `ErrUnsupportedPS`), never a panic or index error. A failed `FrameDecoder` unit leaves the decoder as it was before the call; restoring state on failure is tested (`decoder_reset_test.go`, `framedecoder_recovery_test.go`).
8. **Bounded one-shot decodes.** `DecodeInterleaved` stops at `DefaultMaxDecodedBytes` (1 GiB) with a wrapped `ErrDecodeLimit`; `DecodeInterleavedLimit` takes the ceiling. `ErrDecodeLimit` is a resource limit, not a verdict on the stream; keep it distinct from `ErrCorruptStream`.
9. **Encoder input is validated, rate control cannot spin.** NaN or Inf samples return `ErrInvalidAudio` (the port of the C spectral-coefficient guard). Where the C rate loop would never exit, the Go port returns an error instead of hanging, after the further tries of `encodeFrameOrAttenuate` (rule 1). Do not remove those exits (`internal/enc/encoder.go`: the StrictBitrate lambda floor and the "cannot converge" error).
10. **Steady state does not allocate.** Encode, `EncodeFrame` and decode run at zero allocations per frame; the one exception is the TNS analysis window, allocated the first time a process fits a region length (`hannWindow`, `internal/dsp/lpc.go`). Allocation tests (`pcm/encode_alloc_test.go`, `pcm/decoder_alloc_test.go`, `internal/dec/decode_s16_alloc_test.go`) enforce it, with the bound relaxed only under `-race`. Pooled objects (`EncodeInterleaved` draws from a pool) must be fully reset on reuse.
11. **Concurrency.** `Encoder`, `FrameEncoder`, `Decoder` and `FrameDecoder` are not safe for concurrent use; separate instances are independent. The one-shot helpers are safe for concurrent use.
12. **Typed errors with `%w`.** Sentinels live in `errors.go` (root) and `pcm/decoder.go`, `pcm/decode_oneshot.go`. `ErrUnsupportedSBR` wraps `ErrUnsupported`, `ErrUnsupportedPS` wraps `ErrUnsupportedSBR`, and `ErrNoAudioElement` wraps `ErrCorruptStream`, so `errors.Is` works at every level.
13. **Gapless is the muxer's job.** ADTS cannot signal encoder delay. `aac.EncoderDelay` and `FrameEncoder.Delay` are the contract with go-m4a's edit list; do not change the priming without the sibling in view.

## Layout

```
aac.go, encoder.go   Low-level Encoder, EncoderConfig, FrameSize
adts.go, asc.go      ADTS header building, AudioSpecificConfig
errors.go, simd.go   Sentinels; SIMDEnabled
stats.go             Encoder statistics

pcm/pcm.go           Config and validation
pcm/encoder.go       Encoder (io.WriteCloser, ADTS)
pcm/frameio.go       FrameEncoder (raw access units via callback)
pcm/decoder.go       Decoder, Info, options, decode sentinels
pcm/framedecoder.go  FrameDecoder (NewADTSDecoder, NewRawDecoder)
pcm/*_oneshot.go     EncodeInterleaved[Context], DecodeInterleaved[Limit]

internal/            enc, coder, psy, dec, dsp, mdct, tx, fdsp, window, vlc, bits,
                     tables, fmath, simdbuild, oracletest, quality
tools/               C harnesses (most with a README), gentables, quality, wav2aac
scripts/             fuzz-smoke.sh, bench-encoders.sh
```

Kernels with SIMD variants come in `*_simd.go` and `*_noasm.go` pairs (`internal/dsp`, `internal/psy/hpfilter*.go`, `internal/mdct/fftstage*.go`, `internal/fdsp/fmulwindow*.go`, `internal/dec/packs16*.go`, `internal/simdbuild`). The in-module assembly kernels (design rule 5) share one file pattern: `<kernel>_{simd,noasm}.go` hold only the `...IsSIMD` constant, `*_asm.go` the declarations and their contracts, `*_amd64.{go,s}` and `*_arm64.{go,s}` the availability variable and the code, and `*_other.go` the fallback for `-tags noasm` and other architectures. The scalar loops and the dispatch are in the ordinary Go files that rule 5 names. `internal/tables/tables_gen.go` is emitted by `tools/gentables`; regenerate it, do not hand-edit.

## Testing approach

Tests run without audio hardware. Oracle tests skip when `GOAAC_FFMPEG` is unset, unless `GOAAC_REQUIRE_ORACLE=1` turns a missing oracle into a failure (CI sets it).

- **Regression tests.** New behaviour gets a test. A bug fix gets a regression test that fails before the fix. A test must be able to fail: break the line it pins and confirm it fails.
- **Golden fixtures.** C-harness fixtures live in `internal/*/testdata/`, one set per subsystem. They are generated by the `tools/c*` harnesses against the contraction-off oracle; most tool directories carry a README with the regeneration steps; for the rest, see the tool's source.
- **Fuzzing.** CI runs a smoke job through `scripts/fuzz-smoke.sh` for `FuzzParseADTS`, `FuzzParseASC`, `FuzzDecodeFrame` and `FuzzSpectralBandEquiv` (`internal/dec`), `FuzzDecodeStream` (`pcm`), `FuzzNMRSolveEquiv`, `FuzzNMRBandCurveEquiv` and `FuzzBandCostEquiv` (`internal/coder`), `FuzzHpFilterEquiv` (`internal/psy`), `FuzzAbsPow34Equiv`, `FuzzQuantizeBandsEquiv` and `FuzzMaxAbsEquiv` (`internal/dsp`), `FuzzFFTStageEquiv` (`internal/mdct`), `FuzzIMDCTEquiv` (`internal/tx`), `FuzzVectorFmulWindowEquiv` (`internal/fdsp`). Run a new target in the package that defines it, since a non-matching `-fuzz` pattern passes without running. Any crasher found is committed under `testdata/fuzz` as a regression seed (none exist yet).
- **Quality gate.** `TestQualityBaseline` (`tools/quality`) re-measures the encoder on a deterministic synthetic corpus against `tools/quality/testdata/baseline.json`. Refreshing the baseline is a deliberate, reviewed action.
- **Build states.** The suite must pass in three states: default, `-tags noasm`, and SIMD compiled in but masked with `SIMD_DISABLE=all`. `TestSIMDDisableEnvIsHonoured` proves the masking took effect.
- **Race and non-race.** Some tests shrink or skip under `-race` (`edge_soak_race_test.go`, `pcm/raceflag_race_test.go`), so both lanes matter.
- **Case the quality report leaves out.** `task quality` skips twoloop on `bird-chirps` at 44.1 kHz and 128 kbps (`ffmpegHangs`, `tools/quality/run.go`): go-aac encodes it, ffmpeg never returns. Any failed case fails the run.

## Commands

Go version is read from `go.mod` (currently 1.26). The golangci-lint version is pinned in `.github/workflows/ci.yml` (`GOLANGCI_LINT_VERSION`) so hooks, `task lint` and CI run the same linter.

```
task build         # go build ./...
task test          # go test -v ./...
task test:short    # go test ./...
task test:race     # go test -race ./...
task test:noasm    # race tests with -tags noasm
task test:norace   # suite without the race detector, -count=1
task bench         # all benchmarks with allocation counts
task vet           # go vet for amd64 and arm64, default, noasm and race tags
task lint          # golangci-lint, default, noasm and race tags
task tidy          # go mod tidy and verify
task quality       # go-aac versus ffmpeg report (needs ffmpeg)
task quality:gate  # regression gate against the committed baseline
task check         # build, vet, lint, race, noasm, non-race tests, quality gate
task hooks:install # git config core.hooksPath .githooks
```

Run `task check` before pushing. CI additionally runs the test matrix (Linux, macOS, Windows), the cross-build matrix (linux, darwin, windows on amd64 and arm64, with and without `noasm`), the fuzz smoke job, the differential oracle job (builds the pinned FFmpeg, runs the suite in all three build states), govulncheck and OpenSSF Scorecard. The test and vet jobs do not include 32-bit targets.

## Conventions

- **Lint.** Config is `.golangci.yaml` (adapted from go-flac's), with `depguard` fencing `math` and ruleguard matchers in `rules/`. `modernize` is disabled on purpose (it panicked on Go 1.26 with atomic types); revisit only on a linter upgrade.
- **No `//nolint` without a linter name and a reason.** If a linter is wrong often enough to silence globally, change `.golangci.yaml` with a comment saying why.
- **Errors.** Strings carry the `go-aac:` prefix (`go-aac/pcm:` in `pcm`). Wrap with `%w`.
- **Comments.** Explain why: the C origin and line at the pin, the failure being avoided, the measurement behind a constant. Match the existing density.
- **Docs follow code.** A behaviour change updates the package doc, the README or `doc/` page that describes it, and the sentinel's comment in the same change. Claims about quality and speed (README, `doc/quality.md`, `doc/performance.md`) are measured figures; do not edit them without a measurement. Keep the README short; detail goes in `doc/`.
- **Commits** use an imperative subject with a type prefix (`feat:`, `fix:`, `docs:`, `build:`, `ci:`, `deps:`, `perf:`, `test:`, `refactor:`), optionally scoped (`fix(dec): ...`), with `!` for a breaking change.
- **Git hooks.** `.githooks/pre-commit` runs gofmt on staged Go files, then `golangci-lint run --fix` and a final `golangci-lint run` over the module (skipped when no Go file is staged); `pre-push` guards the commit identity (only the GitHub noreply address is allowed) and runs build and vet. Do not bypass either.
- **Dependencies.** Dependabot keeps Go modules and GitHub Actions current. Runtime dependencies are limited to `tphakala/simd`; do not add another. `golang.org/x/arch` in `go.mod` comes from simd's `asmcheck` and is used by tests only. Generic SIMD primitives go to `simd`, not here (design rule 5).

## Review guidance

For CodeRabbit, Copilot and human reviewers. Rate findings on what a caller of the library would see.

Flag these, they are real defects here:

- Any break of the design rules above: cgo, a new runtime dependency, a `math` import on a per-frame path, a fused multiply-add where the C reference is contraction-off, a SIMD kernel that diverges from the scalar one.
- A change in encoded bytes or decoded samples without updated oracle and golden evidence, or a regenerated fixture with no explanation.
- A panic, index error or unbounded allocation reachable from stream bytes in `internal/dec` or the `pcm` decoders; a failed decode that leaves a `FrameDecoder` in a changed state.
- A resource limit reported as `ErrCorruptStream`, or a corrupt stream reported as a limit or as `ErrUnsupported`.
- A SIMD change made in only one half of a `simd` / `noasm` pair, or a new kernel without an equivalence test.
- A generic primitive written as assembly in this module instead of in `github.com/tphakala/simd` (design rule 5).
- An allocation added to the steady-state encode or decode path, or a pooled object returned dirty.
- A ported function that lost its provenance comment or whose behaviour no longer matches the C at the pin.
- A test that cannot fail on the behaviour it names, or a doc sentence that is false.

Intentional, do not flag:

- C-shaped code in `internal/` (long functions, index loops, C-style naming, goto-like control flow). It stays diffable against upstream; the idiomatic rewrite is a planned later step.
- Conversions that look redundant around a product (`float32(a*b) + c`, `float64(a*b) + c`) and the vendored float64 transcendentals in `internal/fmath/portable_*.go`; they exist to stop FMA fusion and keep architectures identical.
- `gocognit` threshold of 50 and the gocyclo and gocritic exclusions for `internal/fmath/portable_*.go`.
- The encoder accepting only 44.1 and 48 kHz while the decoder accepts the full MPEG-4 rate table.
- ADTS output carrying roughly 1024 samples of priming; callers wanting gapless use `FrameEncoder` with a muxer.
- The `pcm` package name colliding with go-flac's; callers alias the import.
- Large generated tables in `internal/tables/tables_gen.go` and the `.c` harnesses under `tools/`.

## Things that do not belong in the repo

- Design docs, specs, plans, research notes and handoff prompts. `/docs/` is gitignored on purpose.
- Build outputs (`*.test`, `*.out`, `*.exe`, harness binaries, `/wav2aac`, `/quality`), coverage and profile files, `.serena/`, `.claude/` and `.codegraph/`.
- Raw captures or scratch media. Committed media is limited to small fixtures under `testdata/`.
- Credentials, tokens or real email addresses in any file or commit.
