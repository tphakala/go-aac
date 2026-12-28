# Performance

## Benchmarking

`scripts/bench-encoders.sh` compares go-aac against FFmpeg's native AAC
encoder, the C this library is ported from, on the same input (encode
single-threaded, one process, file in and file out), reporting wall time, CPU
seconds, peak RSS and stream size. `GOAAC_FFMPEG` must point at the pinned
oracle build; a distro FFmpeg is refused, because 7.x and earlier ship a
different coder set whose `anmr` is not the `nmr` trellis this library ports.
PROVENANCE.md carries the required configure recipe, including the
`-ffp-contract=off` that is part of the pin. Each run writes to a new private
`go-aac-bench.*` directory under `GOAAC_BENCH_WORK`, or under `$TMPDIR`
(default `/tmp`) when that is unset, and prints its path. The script removes
nothing.

```sh
GOAAC_FFMPEG=/path/to/pinned/ffmpeg scripts/bench-encoders.sh          # generated reproducible input
GOAAC_FFMPEG=/path/to/pinned/ffmpeg scripts/bench-encoders.sh my.wav   # your own WAV
```

Results for `main` at b482e3d (after v0.8.0) on a 120 s 48 kHz mono recording at
128 kbps, over a real broadband recording that keeps the NMR search fully loaded;
a sparse synthetic tone understates it. The clip is the 120 s that start one hour into a
three-hour 16-bit recording; it is not published, so a run on your own audio
will give somewhat different figures. Each figure is the median of five runs on
an otherwise idle machine, with both encoders pinned to one core. The ratio is
CPU seconds, go-aac over FFmpeg; the FFmpeg CLI spawns helper threads, so CPU
time compares more honestly than wall time.

| Coder | Platform | go-aac | FFmpeg | go/C |
| ----- | -------- | -----: | -----: | ---: |
| NMR (default) | Raspberry Pi 5 (Cortex-A76) | 104x realtime | 35x | 0.34x |
| NMR (default) | x86_64 (i5-7260U) | 174x | 47x | 0.27x |
| twoloop | Raspberry Pi 5 (Cortex-A76) | 42x | 56x | 1.33x |
| twoloop | x86_64 (i5-7260U) | 56x | 67x | 1.21x |
| fast | Raspberry Pi 5 (Cortex-A76) | 164x | 135x | 0.82x |
| fast | x86_64 (i5-7260U) | 207x | 152x | 0.73x |

On the default NMR coder go-aac is **about three times as fast as the C**, using 66%
less CPU time on the Pi 5 (0.34x) and 73% less on the i5-7260U (0.27x), in
**about a quarter of the memory** (3.0 to 3.5 MB peak RSS, against 11 to 13 MB for
FFmpeg). The fast coder is ahead as well, by 18% and 27%. The twoloop coder stays
behind, at 1.2x to 1.3x. Stream sizes track FFmpeg closely at the same bitrate,
within about 0.001% for NMR and on the order of 0.01% for the other coders. These
numbers moved a long way from the first baseline, where the NMR coder cost about
twice the C's CPU time.

The gap that closed was compiler auto-vectorization, now hand-written. GCC emits
631 packed floating-point arithmetic instructions in `aaccoder.o` from plain C,
concentrated in the NMR quantizer search; Go's compiler emits none anywhere in
the equivalent package. Disabling FFmpeg's hand-written assembly (`-cpuflags 0`)
changes AAC encoding by only about 1%, so the gap was never the asm. The default
SIMD kernels below reproduce that vectorization for the NMR trellis, the
quantizer and the band cost, and cost all scalefactor candidates of a band in one
pass, which is what took the default coder past the C. The twoloop search is not
targeted as heavily and keeps part of the gap. The scalar port remains the
canonical reference.

Steady-state encoding is allocation-free (0 allocs/frame) for every coder, mono
and stereo. Decoding is far cheaper: `pcm.Decoder` turns a 128 kbps 48 kHz
stream into 16-bit PCM at about 1450x real time for mono and 850x for stereo on
the Pi 5, and 2330x and 1440x on the i5-7260U (one core, best of 32 passes over
120 s of mono and 60 s of stereo audio). With `-tags noasm` that is 710x and 390x
on the Pi 5, and 1070x and 590x on the i5. It is likewise allocation-free per
frame in steady state.

## Profiling

Profile on Linux. On darwin/arm64, pprof fabricates hot spots: it has parked 10%
to 16% of encode on cheap bulk-memory leaves
(`encoding/binary.littleEndian.Uint16`, `runtime.memmove`) that direct
measurement puts at 0.2% and 0.04%, wrong by 47x and 260x, and the phantom moves
between runs while landing on whatever streaming leaf is nearby. The same
benchmarks on linux/amd64 and linux/arm64 are clean, and
cumulative shares for large subsystems stay trustworthy on macOS; it is leaf
attribution that is not. If you must profile on a Mac, reconcile every leaf
number against call counts before acting on it: count the calls, microbenchmark
the leaf at the shapes the real encode drives, multiply, and compare against
encode wall time. A disagreement above about 2x means the profile is wrong, not
the arithmetic. Run benchmark cases isolated and min-of-N when a number will feed
a decision; a back-to-back batch produced a spurious 1.9x on one case here.

## SIMD kernels (default, opt out with `-tags noasm`)

By default the hottest kernels are SIMD implementations. Most are
built on [github.com/tphakala/simd](https://github.com/tphakala/simd): the
AbsPow34 magnitude transform (`|x|^(3/4)`), the QuantizeBands quantizer, the peak scan
that detects near-clipping windows and finds the peaks for the attack detection, the LAME high-pass filter of the
psychoacoustic model, and the butterfly stage of the forward MDCT, and in the decoder
the window overlap-add and the packing to 16-bit PCM. The `simd`
library picks the widest path the CPU supports at runtime and falls back to pure
Go on any CPU without it. All use NEON on arm64. On x86_64 the two of the decoder use
AVX2 and the others AVX (AbsPow34 and the peak scan with an SSE path below that, the
MDCT stage with an SSE2 one). Four more kernels are Go assembly in this module: the
forward step of the NMR Viterbi trellis, node cost included, the NMR band cost curves,
which cost all scalefactor candidates of a band at once, one per vector lane, the
cost-only band cost behind the other rate-distortion estimates, and the inverse MDCT of
the decoder. These four use AVX2 on x86_64
and NEON on arm64, with the scalar loop on any other CPU and under
`SIMD_DISABLE`. Every backend is bit-identical, so the default build produces
byte-identical output to the scalar path and passes the same differential oracle
gate, not a relaxed PSNR tier.

Building with `-tags noasm` selects the pure-Go scalar kernels instead: no
assembly in the binary and the `simd` dependency linked out entirely, for a
smaller and more easily audited build. The scalar kernels stay canonical and are
the reference the SIMD ones are gated against.

Measured full-encode speedups of the SIMD default over the `-tags noasm` scalar
build for `main` at b482e3d: `BenchmarkEncodeFrames` over a 120 s 48 kHz mono
recording at 128 kbps, one pinned core, `GOMAXPROCS=1`, 10 interleaved rounds per build,
`benchstat` medians (every row p < 0.01). Every percentage here is a reduction
in encode time, so 30% faster means the SIMD default spends 30% less time, not
that it does 30% more work per second:

| Coder | Raspberry Pi 5 (Cortex-A76, NEON) | x86_64 i5-7260U (AVX2) |
| ----- | --------------------------------: | ---------------------: |
| NMR (default) | 65% faster (3.29 s to 1.14 s) | 75% faster (2.77 s to 0.68 s) |
| twoloop | 15% faster (3.36 s to 2.86 s) | 19% faster (2.63 s to 2.14 s) |
| fast | 32% faster (1.04 s to 0.71 s) | 39% faster (0.94 s to 0.57 s) |

The seconds are one `BenchmarkEncodeFrames` pass over the recording. They time
the codec alone in a warm loop, so they do not correspond to the realtime
multiples in the `bench-encoders.sh` table above, which are whole-process wall
clock. Every SIMD kernel listed above is byte-identical to the scalar port, so
the choice is a pure speed knob with no effect on output.

The two builds differ only in speed, and because `-tags noasm` silently drops to
the scalar path a downstream release can end up there unnoticed.
`aac.SIMDEnabled()` reports which kernel set was compiled in, so a build or
startup check can assert it:

```go
if !aac.SIMDEnabled() {
    log.Println("go-aac: scalar kernels (built with -tags noasm); the default build has the SIMD ones")
}
```

The answer describes what was compiled in, not what the CPU running the binary
supports.
