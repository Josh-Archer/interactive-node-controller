// Command recovery-report checks a desktop recovery evidence bundle.
// It exits non-zero when detection, admission, eviction acceptance, and
// resource release are inconsistent or when a Kind report claims performance.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/Josh-Archer/interactive-node-controller/internal/recovery"
)

func main() {
	os.Exit(run(os.Args, os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) != 3 || args[1] != "-report" {
		fmt.Fprintln(stderr, "usage: recovery-report -report path.json")
		return 2
	}
	raw, err := os.ReadFile(args[2])
	if err != nil {
		fmt.Fprintf(stderr, "read report: %v\n", err)
		return 1
	}
	report, err := decodeReport(raw)
	if err != nil {
		fmt.Fprintf(stderr, "decode report: %v\n", err)
		return 1
	}
	problems := recovery.Evaluate(report)
	if len(problems) != 0 {
		for _, problem := range problems {
			fmt.Fprintln(stderr, problem)
		}
		return 1
	}
	fmt.Fprintf(stdout, "report accepted environment=%s performanceClaimed=%v scenarios=%d\n", report.Environment, report.PerformanceClaimed, len(report.Scenarios))
	return 0
}

// decodeReport rejects unknown fields and any token after the one JSON value.
// Decoder.Decode stops after the first value, so a second value would otherwise be ignored.
func decodeReport(raw []byte) (recovery.Report, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var report recovery.Report
	if err := dec.Decode(&report); err != nil {
		return recovery.Report{}, err
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return recovery.Report{}, fmt.Errorf("trailing data after JSON value")
		}
		return recovery.Report{}, fmt.Errorf("trailing data after JSON value: %w", err)
	}
	return report, nil
}
