// Command llbench builds a synthetic image folder and measures what the
// backend's whole-folder work costs in time and memory. It is a measurement
// tool, not part of the app: nothing under internal/ imports it, and it talks
// to the same in-process api.Server the Wails host uses.
//
//	llbench gen   -out <dir> [flags]
//	llbench bench -folder <dir> -scenario <name> [flags]
//
// Run one scenario per invocation. Peak working set is a process-lifetime
// counter, so two scenarios in one process cannot be told apart.
package main

import (
	"fmt"
	"os"
	"strings"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "gen":
		err = runGen(os.Args[2:])
	case "bench":
		err = runBench(os.Args[2:])
	case "help", "-h", "--help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "llbench: unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "llbench: "+err.Error())
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `llbench — synthetic dataset generator and backend memory/time harness

  llbench gen   -out <dir> [flags]                     write a synthetic image folder
  llbench bench -folder <dir> -scenario <name> [flags] measure one backend operation

Scenarios:
`)
	for _, s := range scenarios {
		mark := ""
		if s.destructive {
			mark = "  (writes to the dataset; needs -yes)"
		}
		fmt.Fprintf(os.Stderr, "  %-10s %s%s\n", s.name, s.what, mark)
	}
	fmt.Fprint(os.Stderr, `
Run 'llbench gen -h' or 'llbench bench -h' for the flags.

Example (Windows, a 10k folder with 200 large frames, then the thumbnail path):
  go run ./cmd/llbench gen -out D:\llbench\ds10k -count 10000 -big 200 -dry-run
  go run ./cmd/llbench gen -out D:\llbench\ds10k -count 10000 -big 200
  go run ./cmd/llbench bench -folder D:\llbench\ds10k -scenario open   -cold -json
  go run ./cmd/llbench bench -folder D:\llbench\ds10k -scenario thumbs -cold -json

Compare a fix by running the same scenario before and after on the same folder,
with -cold both times, and diffing the peak numbers.
`)
}

func scenarioNames() string {
	names := make([]string, 0, len(scenarios))
	for _, s := range scenarios {
		names = append(names, s.name)
	}
	return strings.Join(names, ", ")
}

// humanBytes formats a byte count the way the report reads best: three
// significant digits, binary units.
func humanBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for v := n / unit; v >= unit && exp < 4; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTP"[exp])
}
