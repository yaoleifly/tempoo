package herdr

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
)

// Reading a chat's latest turn by its lines. A name is asked for each time
// an agent starts or stops working, for the tab and again for the Live
// Activity, and an agent that worked for an hour has its ask hundreds of
// megabytes back. Read as pages, every tool result on the way was parsed
// to be thrown away: 19 GB in the first three minutes after a start.

// turnScanBytes is how far back a latest turn is looked for; past it the
// chat goes by the turn it began with.
const turnScanBytes = 1 << 30

// turnMarkBytes is how much of a transcript's end is compared to tell that
// it only grew.
const turnMarkBytes = 512

// readTurn is ReadLatestTurn, of which it reads only the lines that can hold
// a message when t is one local file of them. Pages of items it counts in
// bytes instead: a turn of thousands of steps is found where ReadLatestTurn
// would have given up on it.
func readTurn(t TurnTailReader) (*LatestTurn, error) {
	tr, _ := t.(*herdrtranscript.Transcript)
	if _, ok := turnSourceOf(t); !ok {
		return ReadLatestTurn(t)
	}
	words := tr.Words()
	var tail turnTail
	at := int64(-1) // where the ask's line ends
	cut, err := words.LinesBackAt(context.Background(), turnScanBytes, func(line []byte, end int64) bool {
		// Once the reply is known, only the user's lines matter.
		holds := words.MayHoldMessage
		if tail.reply != "" {
			holds = words.MayHoldUser
		}
		if !holds(line) {
			return true
		}
		items, err := words.Parse(line, nil)
		if err == nil && tailAsk(&tail, items) >= 0 {
			at = end
		}
		return at < 0
	})
	switch {
	case err != nil:
		return nil, err
	case at >= 0:
		// What was sent in a row with it is told by the items between.
		page, err := words.ReadBefore(at, turnRowWant)
		if err != nil {
			return nil, err
		}
		for u := len(page.Items) - 1; u >= 0; u-- {
			if isSubstantiveAsk(page.Items[u]) {
				return turnAsked(words, page, u, tail.reply, latestTurnStepWant, latestTurnMaxPages)
			}
		}
		return ReadLatestTurn(words) // rewritten under the read
	case cut:
		return headTurn(words, &tail, latestTurnFirstWant)
	}
	return replyTurn(&tail), nil
}

// turnRowWant is how many items before an ask are read first.
const turnRowWant = 8

// turnMark is a sum of what stands right before size in file, "" when it
// can't be read.
func turnMark(file string, size int64) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	b := make([]byte, min(size, turnMarkBytes))
	if len(b) == 0 {
		return ""
	}
	if _, err := io.ReadFull(io.NewSectionReader(f, size-int64(len(b)), int64(len(b))), b); err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// stillInTurn reports whether t, now as src says, is still in the turn had
// tells: the file only grew, by lines that hold no ask but nudges.
func stillInTurn(t TurnTailReader, src turnSource, had keptTurn) bool {
	tr, _ := t.(*herdrtranscript.Transcript)
	if tr == nil || had.Title == "" || had.Mark == "" || src.size < had.Size || turnMark(src.path, had.Size) != had.Mark {
		return false
	}
	words, still := tr.Words(), true
	err := words.LinesSince(context.Background(), had.Size, func(line []byte) bool {
		if !words.MayHoldUser(line) {
			return true
		}
		items, err := words.Parse(line, nil)
		if err != nil {
			still = false
		}
		for _, it := range items {
			still = still && !isSubstantiveAsk(it)
		}
		return still
	})
	return err == nil && still
}
