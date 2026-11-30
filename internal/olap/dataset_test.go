package olap

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

const (
	testDatasetA = "0123456789abcdef0123456789abcdef"
	testDatasetB = "fedcba9876543210fedcba9876543210"
)

func TestClaimDatasetBindsOnceAndKeepsFirstIdentity(t *testing.T) {
	root := t.TempDir()
	first, err := ClaimDataset(root, testDatasetA)
	if err != nil || !first.Claimed || first.DatasetID != testDatasetA {
		t.Fatalf("first claim: %#v %v", first, err)
	}
	second, err := ClaimDataset(root, testDatasetB)
	if err != nil || second.Claimed || second.DatasetID != testDatasetA {
		t.Fatalf("second claim must return the existing identity: %#v %v", second, err)
	}
	again, err := ClaimDataset(root, testDatasetA)
	if err != nil || !again.Claimed || again.DatasetID != testDatasetA {
		t.Fatalf("repeated claim must be idempotent: %#v %v", again, err)
	}
	if _, err := ClaimDataset(root, "not-an-id"); err == nil {
		t.Fatal("malformed identity must be rejected")
	}
}

func TestClaimDatasetIsAtomicUnderConcurrency(t *testing.T) {
	root := t.TempDir()
	ids := []string{testDatasetA, testDatasetB, "11111111111111111111111111111111", "22222222222222222222222222222222"}
	results := make([]DatasetClaimResult, len(ids))
	var wg sync.WaitGroup
	for index, id := range ids {
		wg.Add(1)
		go func(index int, id string) {
			defer wg.Done()
			result, err := ClaimDataset(root, id)
			if err != nil {
				t.Error(err)
			}
			results[index] = result
		}(index, id)
	}
	wg.Wait()

	winners := 0
	for _, result := range results {
		if result.DatasetID != results[0].DatasetID {
			t.Fatalf("claims disagree on the bound identity: %#v", results)
		}
		if result.Claimed {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("exactly one claim must win, got %d: %#v", winners, results)
	}
	leftovers, _ := filepath.Glob(filepath.Join(root, ".dataset-*"))
	if len(leftovers) != 0 {
		t.Fatalf("temporary claim files were left behind: %v", leftovers)
	}
}

func TestVerifyDataset(t *testing.T) {
	root := t.TempDir()
	if err := VerifyDataset(root, ""); err != nil {
		t.Fatalf("empty expectation must skip the check: %v", err)
	}
	if err := VerifyDataset(root, testDatasetA); !errors.Is(err, ErrDatasetUnbound) {
		t.Fatalf("unbound root must be reported: %v", err)
	}
	if _, err := ClaimDataset(root, testDatasetA); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDataset(root, testDatasetA); err != nil {
		t.Fatalf("matching identity must pass: %v", err)
	}
	if err := VerifyDataset(root, testDatasetB); !errors.Is(err, ErrDatasetMismatch) {
		t.Fatalf("different identity must be reported: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, DatasetIDFile), []byte("garbage\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDataset(root, testDatasetA); err == nil {
		t.Fatal("corrupt marker must be reported")
	}
}

func TestPublisherRejectsWrongDataset(t *testing.T) {
	publisher, datasetRoot, stagingRoot := newTestPublisher(t, 1)
	stageOLAPRequest(t, stagingRoot, "dataset-1")
	request := PublishRequest{
		SchemaVersion: DatasetSchemaVersion,
		Table:         "zt_bug",
		Mode:          ModeSnapshot,
		SyncID:        "dataset-1",
		Schema:        testOLAPSchema(),
		DatasetID:     testDatasetA,
	}
	if _, err := publisher.Publish(context.Background(), request); !errors.Is(err, ErrDatasetUnbound) {
		t.Fatalf("publish to an unbound root must fail: %v", err)
	}
	if _, err := os.Stat(filepath.Join(datasetRoot, "manifests", "zt_bug.json")); !os.IsNotExist(err) {
		t.Fatalf("rejected publish must not write a Manifest: %v", err)
	}

	if _, err := ClaimDataset(datasetRoot, testDatasetB); err != nil {
		t.Fatal(err)
	}
	if _, err := publisher.Publish(context.Background(), request); !errors.Is(err, ErrDatasetMismatch) {
		t.Fatalf("publish to another dataset must fail: %v", err)
	}
	if _, err := publisher.Unpublish(context.Background(), UnpublishRequest{SchemaVersion: DatasetSchemaVersion, Table: "zt_bug", DatasetID: testDatasetA}); !errors.Is(err, ErrDatasetMismatch) {
		t.Fatalf("unpublish on another dataset must fail: %v", err)
	}

	request.DatasetID = testDatasetB
	if _, err := publisher.Publish(context.Background(), request); err != nil {
		t.Fatalf("publish to the bound dataset must succeed: %v", err)
	}
}

// A part produced long ago and replaced just now must survive cleanup until
// the grace period has passed since its retirement, because other nodes may
// still be reading the previous Manifest.
func TestCleanupMeasuresGraceFromRetirement(t *testing.T) {
	publisher, datasetRoot, stagingRoot := newTestPublisher(t, 1)
	schema := testOLAPSchema()
	clock := time.Date(2026, 10, 26, 8, 0, 0, 0, time.UTC)
	publisher.now = func() time.Time { return clock }

	stageOLAPRequest(t, stagingRoot, "retire-1")
	first, err := publisher.Publish(context.Background(), PublishRequest{SchemaVersion: DatasetSchemaVersion, Table: "zt_bug", Mode: ModeSnapshot, SyncID: "retire-1", Schema: schema})
	if err != nil {
		t.Fatal(err)
	}
	oldPart := filepath.Join(datasetRoot, filepath.FromSlash(first.Manifest.Buckets["all"][0].Path))
	longAgo := clock.Add(-48 * time.Hour)
	if err := os.Chtimes(oldPart, longAgo, longAgo); err != nil {
		t.Fatal(err)
	}

	clock = time.Date(2026, 10, 26, 10, 0, 0, 0, time.UTC)
	stageOLAPRequest(t, stagingRoot, "retire-2")
	if _, err := publisher.Publish(context.Background(), PublishRequest{SchemaVersion: DatasetSchemaVersion, Table: "zt_bug", Mode: ModeSnapshot, SyncID: "retire-2", ExpectedGeneration: 1, Schema: schema}); err != nil {
		t.Fatal(err)
	}

	result, err := publisher.Cleanup(clock.Add(10*time.Minute), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if result.RemovedParts != 0 {
		t.Fatalf("recently retired part was removed inside the grace period: %#v", result)
	}
	if _, err := os.Stat(oldPart); err != nil {
		t.Fatalf("recently retired part must still exist: %v", err)
	}

	result, err = publisher.Cleanup(clock.Add(2*time.Hour), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if result.RemovedParts != 1 {
		t.Fatalf("retired part must be removed after the grace period: %#v", result)
	}
	ledgers, _ := filepath.Glob(filepath.Join(datasetRoot, retiredDir, "*.json"))
	if len(ledgers) != 0 {
		t.Fatalf("settled retirement ledgers must be removed: %v", ledgers)
	}
}

func TestUnpublishRecordsRetiredParts(t *testing.T) {
	publisher, datasetRoot, stagingRoot := newTestPublisher(t, 1)
	clock := time.Date(2026, 10, 26, 10, 0, 0, 0, time.UTC)
	publisher.now = func() time.Time { return clock }
	stageOLAPRequest(t, stagingRoot, "unpublish-1")
	published, err := publisher.Publish(context.Background(), PublishRequest{SchemaVersion: DatasetSchemaVersion, Table: "zt_bug", Mode: ModeSnapshot, SyncID: "unpublish-1", Schema: testOLAPSchema()})
	if err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(datasetRoot, filepath.FromSlash(published.Manifest.Buckets["all"][0].Path))
	longAgo := clock.Add(-48 * time.Hour)
	if err := os.Chtimes(part, longAgo, longAgo); err != nil {
		t.Fatal(err)
	}
	if _, err := publisher.Unpublish(context.Background(), UnpublishRequest{SchemaVersion: DatasetSchemaVersion, Table: "zt_bug"}); err != nil {
		t.Fatal(err)
	}
	if result, err := publisher.Cleanup(clock.Add(time.Minute), time.Hour); err != nil || result.RemovedParts != 0 {
		t.Fatalf("unpublished part must survive the grace period: %#v %v", result, err)
	}
	if result, err := publisher.Cleanup(clock.Add(2*time.Hour), time.Hour); err != nil || result.RemovedParts != 1 {
		t.Fatalf("unpublished part must be removed after the grace period: %#v %v", result, err)
	}
}
