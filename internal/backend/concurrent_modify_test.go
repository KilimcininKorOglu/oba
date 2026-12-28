package backend

import (
	"fmt"
	"sync"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// Every successful modify stays in the entry, also when clients change the entry
// at the same time (RFC 4511, 4.6: a modify is atomic).
func TestConcurrentModifiesKeepEveryChange(t *testing.T) {
	b := newDirectory(t)
	const writers = 40
	errs := make([]error, writers)

	var wg sync.WaitGroup
	for i := range writers {
		wg.Go(func() {
			errs[i] = b.Modify(testAliceDN, []Modification{
				{Type: ModAdd, Attribute: "description", Values: []string{fmt.Sprintf("value %d", i)}},
			})
		})
	}
	wg.Wait()

	for _, err := range errs {
		testutil.NoError(t, err)
	}
	entry := testutil.Must(b.getEntry(testAliceDN))(t)
	testutil.Equal(t, "stored values", len(entry.GetAttribute("description")), writers)
}
