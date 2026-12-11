package workdesk

import (
	"errors"
	"fmt"
	"os"
)

// HighestControlSeq reports the highest sequence in complete, valid control lines.
func HighestControlSeq(path string) (int64, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read the control file: %w", err)
	}
	// Malformed lines are skipped here and reported by the resident watcher;
	// seeding only needs the highest valid sequence.
	messages, _, _ := decodeControlMessages(data, 0)
	var highest int64
	for _, message := range messages {
		highest = max(highest, message.Seq)
	}
	return highest, nil
}
