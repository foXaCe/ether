package availability

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/braedonsaunders/ether/internal/core"
)

type publishedEvidenceReader interface {
	PublishedDiscoveryEvidence(context.Context, []core.RatingKey, []core.RatingKey, core.Filter) (map[core.RatingKey]core.PublishedDiscoveryEvidence, error)
}

type publishedEvidenceMemoKey struct{}

type publishedEvidenceScope struct {
	memo                 *core.SearchMemo
	gateRevision         string
	visibilityGeneration uint64
}

type publishedEvidenceMemo struct {
	mu    sync.Mutex
	found map[core.RatingKey]core.PublishedDiscoveryEvidence
}

// readPublishedEvidence lets later checks in the same search or page reuse
// raw gate evidence for the same titles. Title policy, scope, dates and
// playback pins are still evaluated for each projection. Fresh policy proofs
// use an unmarked context.
//
// A read is shared only by checks of exactly the same titles. Rows of one
// page check their titles concurrently; sharing evidence title by title
// made the number of reads depend on which row asked first.
func (s *Service) readPublishedEvidence(ctx context.Context, reader publishedEvidenceReader, shows, releases []core.RatingKey, f core.Filter) (map[core.RatingKey]core.PublishedDiscoveryEvidence, error) {
	scope, _ := ctx.Value(publishedEvidenceMemoKey{}).(publishedEvidenceScope)
	if scope.memo == nil {
		return reader.PublishedDiscoveryEvidence(ctx, shows, releases, f)
	}
	id := fmt.Sprintf("published-discovery:%p:%s:%d:%s:%d:%d:%d:%d:%d:%t:%t:%t:%s:%s",
		s, scope.gateRevision, scope.visibilityGeneration, f.GatePolicy, f.GateRev, f.GateNow, f.ShowGateCutoff, f.EpisodeGateCutoff, f.GateSeedCutoff, f.GateShowAired, f.DigitalDiscovery, f.DigitalDateEvidence,
		evidenceKeySet(shows), evidenceKeySet(releases))
	value, ok := scope.memo.Load(id)
	if !ok {
		value = scope.memo.LoadOrStore(id, &publishedEvidenceMemo{})
	}
	batch := value.(*publishedEvidenceMemo)
	batch.mu.Lock()
	defer batch.mu.Unlock()
	if batch.found == nil {
		read, err := reader.PublishedDiscoveryEvidence(ctx, shows, releases, f)
		if err != nil {
			return nil, err
		}
		if read == nil {
			read = map[core.RatingKey]core.PublishedDiscoveryEvidence{}
		}
		batch.found = read
	}
	found := make(map[core.RatingKey]core.PublishedDiscoveryEvidence, len(shows)+len(releases))
	for _, keys := range [][]core.RatingKey{shows, releases} {
		for _, key := range keys {
			found[key] = batch.found[key]
		}
	}
	return found, nil
}

// evidenceKeySet names a set of titles independently of order and repeats.
func evidenceKeySet(keys []core.RatingKey) string {
	sorted := slices.Clone(keys)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	var b strings.Builder
	for _, key := range sorted {
		b.WriteString(strconv.FormatInt(int64(key), 36))
		b.WriteByte(',')
	}
	return b.String()
}
