package threadshttp

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// bigSettled is settled with a reply of 200 steps, 6,000 characters each.
func bigSettled(t *testing.T, db *sql.DB) {
	t.Helper()
	thread(t, db, "t", "T", `{"activePath":["u","a"],"_activePathRebuilt":true,"chronology":`+chron0+`}`)
	row(t, db, "u", "t", "", t0, userHello)
	step := `{"type":"tool-Bash","toolCallId":"c","state":"output-available","output":"` + strings.Repeat(`line\n`, 1000) + `"}`
	row(t, db, "a", "t", "u", t1, `{"id":"a","role":"assistant","parts":[`+strings.Repeat(step+",", 199)+step+`]}`)
}

// bytesOf is what one f allocates.
func bytesOf(f func()) int64 {
	r := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			f()
		}
	})
	return r.AllocedBytesPerOp()
}

// The look for repairs reads the whole chat; the read behind it did so again.
func TestReadThreadRepairedReadsOnce(t *testing.T) {
	db, _, _ := setupB22(t, nil)
	bigSettled(t, db)
	ctx := context.Background()
	var plain, repaired *jsonx.Object
	once := bytesOf(func() {
		if err := readTx(ctx, db, func(tx dbtx) (err error) { plain, err = readThread(tx, "t", true); return err }); err != nil {
			t.Fatal(err)
		}
	})
	got := bytesOf(func() {
		var err error
		if repaired, err = ReadThreadRepaired(ctx, db, "t"); err != nil {
			t.Fatal(err)
		}
	})
	if js(plain) != js(repaired) {
		t.Fatal("the thread handed over is not the thread read")
	}
	if got > once*14/10 {
		t.Fatalf("ReadThreadRepaired allocates %d KB, one read %d KB", got>>10, once>>10)
	}
}
