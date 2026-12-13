package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/DerrickGold/snesrecomp-go/internal/upd77c25"
)

// translateDsp1 writes the C translation of a player's DSP-1 firmware image.
// The output is derived from the image and belongs with the generated game
// code: built locally, never committed or shared.
func translateDsp1(args []string) error {
	flags := flag.NewFlagSet("dsp1", flag.ContinueOnError)
	firmware := flags.String("firmware", "", "8192-byte uPD77C25 image: 2048 program words, then 1024 data words")
	out := flags.String("out", "", "C file to write")
	layout := flags.String("layout", "detect", "byte order of the image's words: detect, little or big")
	nativeCommands := flags.Bool("native-commands", false, "specialize statically proven DSP-1 command phases")
	hle := flags.Bool("experimental-dsp1-hle", false, "replace all verified DSP-1 command phases with fixed-point math (requires --native-commands)")
	projection := flags.Bool("experimental-projection-math", false, "use fixed-point math for the verified DSP-1 $06 phase (requires --native-commands)")
	live := flags.Bool("experimental-phase-liveness", false, "remove overwritten stack and flag writes in proven DSP phases")
	extra := flags.Int("experimental-extra-phase-limit", 0, "maximum graph nodes per additional proven wait phase (requires --native-commands)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *extra < 0 || *extra > upd77c25.MaxNativePhaseNodes {
		return fmt.Errorf("--experimental-extra-phase-limit must be 0..%d", upd77c25.MaxNativePhaseNodes)
	}
	if *hle && !*nativeCommands {
		return errors.New("--experimental-dsp1-hle requires --native-commands")
	}
	if *projection && !*nativeCommands {
		return errors.New("--experimental-projection-math requires --native-commands")
	}
	if *live && !*nativeCommands {
		return errors.New("--experimental-phase-liveness requires --native-commands")
	}
	if *extra != 0 && !*nativeCommands {
		return errors.New("--experimental-extra-phase-limit requires --native-commands")
	}
	if *firmware == "" || *out == "" || flags.NArg() != 0 {
		return errors.New("dsp1 needs --firmware IMAGE and --out FILE.c")
	}
	image, err := os.ReadFile(*firmware)
	if err != nil {
		return err
	}
	var program *upd77c25.Program
	switch *layout {
	case "detect":
		var bigEndian bool
		if program, bigEndian, err = upd77c25.DecodeDetect(image); err == nil && bigEndian {
			*layout = "big"
		} else if err == nil {
			*layout = "little"
		}
	case "little", "big":
		program, err = upd77c25.Decode(image, *layout == "big")
	default:
		return fmt.Errorf("unknown --layout %q", *layout)
	}
	if err != nil {
		return err
	}
	source, summary := upd77c25.TranslateWithOptions(program, image, upd77c25.TranslateOptions{
		NativeCommands:  *nativeCommands,
		ExtraPhaseLimit: *extra,
		PhaseLiveness:   *live,
		ProjectionMath:  *projection,
		CommandHLE:      *hle,
	})
	if *hle && !summary.CommandHLE {
		return errors.New("--experimental-dsp1-hle requires the verified little-endian DSP-1 firmware and complete wait set")
	}
	if *projection && !summary.ProjectionMath {
		return errors.New("--experimental-projection-math requires the verified DSP-1 firmware and projection phase")
	}
	if err := os.WriteFile(*out, []byte(source), 0o644); err != nil {
		return err
	}
	if summary.CommandHLE {
		fmt.Fprintf(os.Stderr, "v2regen: dsp1: %s-endian image %s: command HLE for all %d host waits\n",
			*layout, summary.ImageSHA256[:12], summary.Waits)
		return nil
	}
	fmt.Fprintf(os.Stderr, "v2regen: dsp1: %s-endian image %s: %d reachable words, %d waits for the host, %d resume points; flags formed at %d of %d ALU words\n",
		*layout, summary.ImageSHA256[:12], summary.Reachable, summary.Waits, summary.Entries,
		summary.AluWords-summary.FlagsSkipped, summary.AluWords)
	if summary.ProjectionMath {
		fmt.Fprintln(os.Stderr, "v2regen: dsp1: fixed-point projection math enabled for $06")
	}
	if *nativeCommands {
		fmt.Fprintf(os.Stderr, "v2regen: dsp1: %d native command phases (other phases use the generic translation)\n", summary.NativePhases)
	}
	return nil
}
