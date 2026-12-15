package regen

import (
	"maps"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
)

// The caller selects enabled passes. A measured zero is useful evidence;
// omit passes without a reliable counter rather than inferring a change
// from configuration, declarations, or the number of candidate functions.
func optimizationEvidence(report Report, c *codegen.CompactCatalog) map[string]int {
	counts := map[string]int{"dead-nz": report.RemovedNZ, "prune-proven-call-mx": report.ProvenCallSites}
	if report.GeneratedSHA256 != "" {
		counts["outline-function-entry"] = report.OutlinedEntries
		counts["share-return-blocks"] = report.SharedReturnSites
	}
	if report.CompactCode {
		counts["direct-wram"] = report.DirectWRAMTransfers
		counts["outline-tail-transfers"] = report.TailTransferSites
		counts["share-ir-routines"] = report.SharedIRRoutineEntries
		counts["share-resolved-dispatch"] = report.SharedDispatchSites
		counts["share-intersections"] = report.SharedIntersections.Regions
	}
	if c != nil {
		maps.Copy(counts, c.PassCounts())
	}
	return counts
}
