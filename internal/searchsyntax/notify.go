package searchsyntax

import (
	"fmt"
	"os"

	"github.com/rs/zerolog/log"
)

// One unique marker per committed change. A concurrent update cannot be
// acknowledged by deleting the marker for a previous update to the same ID.
// Payloads are never persisted here. The single writer reads current MySQL state.
func notify(kind string, id int) {
	if !Unified() || id <= 0 {
		return
	}
	dir := os.Getenv("SEARCH_QUEUE_DIR")
	if dir == "" {
		return
	}
	f, err := os.CreateTemp(dir, fmt.Sprintf("%s-%d-", kind, id))
	if err == nil {
		err = f.Close()
	}
	if err != nil {
		log.Error().Err(err).Msg("search notification failed; reconciliation will retry")
	}
}
func FloorChanged(id int) { notify("floor", id) }
func HoleChanged(id int)  { notify("hole", id) }
