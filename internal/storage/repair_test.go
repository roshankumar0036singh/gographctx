package storage

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
)

func writeRepairTestWAL(t *testing.T, path string) int64 {
	t.Helper()
	wal, err := OpenWAL(path, WALOptions{})
	if err != nil {
		t.Fatalf("OpenWAL: %v", err)
	}
	if _, err := wal.AppendRemoveFile("pkg/first.go"); err != nil {
		t.Fatalf("append first WAL frame: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat WAL after first frame: %v", err)
	}
	firstFrameEnd := info.Size()
	if _, err := wal.AppendRemoveFile("pkg/last.go"); err != nil {
		t.Fatalf("append trailing WAL frame: %v", err)
	}
	if err := wal.Close(); err != nil {
		t.Fatalf("close WAL: %v", err)
	}
	return firstFrameEnd
}

func TestRepairWALTruncatesOnlyCorruptTrailingFrameWithValidSnapshot(t *testing.T) {
	dir := t.TempDir()
	snapshotPath := filepath.Join(dir, SnapshotFileName)
	walPath := filepath.Join(dir, WALFileName)
	g, _ := buildSampleGraph(t, false)
	if _, err := WriteSnapshot(snapshotPath, g, WriteOptions{}); err != nil {
		t.Fatalf("WriteSnapshot: %v", err)
	}

	firstFrameEnd := writeRepairTestWAL(t, walPath)
	walBytes := mustReadFile(t, walPath)
	walBytes[len(walBytes)-1] ^= 0xff
	mustWriteFile(t, walPath, walBytes)

	snapshotGraph, _, err := ReadSnapshot(snapshotPath)
	if err != nil {
		t.Fatalf("ReadSnapshot: %v", err)
	}
	if _, err := ReplayWAL(walPath, snapshotGraph, false); !errors.Is(err, ErrCorruptWAL) {
		t.Fatalf("strict replay should reject the CRC32C-corrupt tail, got %v", err)
	}

	result, err := RepairWAL(snapshotPath, walPath)
	if err != nil {
		t.Fatalf("RepairWAL: %v", err)
	}
	if !result.TruncatedTail || result.FramesApplied != 1 || result.LastValidOffset != firstFrameEnd {
		t.Fatalf("unexpected repair result: %+v, first frame ends at %d", result, firstFrameEnd)
	}
	info, err := os.Stat(walPath)
	if err != nil {
		t.Fatalf("stat repaired WAL: %v", err)
	}
	if info.Size() != firstFrameEnd {
		t.Fatalf("expected WAL truncated to %d bytes, got %d", firstFrameEnd, info.Size())
	}

	replayedGraph, _, err := ReadSnapshot(snapshotPath)
	if err != nil {
		t.Fatalf("ReadSnapshot after repair: %v", err)
	}
	replayed, err := ReplayWAL(walPath, replayedGraph, false)
	if err != nil || replayed.FramesApplied != 1 {
		t.Fatalf("repaired WAL should pass strict CRC32C replay: result=%+v err=%v", replayed, err)
	}
}

func TestRepairWALDoesNotModifyWALWhenSnapshotChecksumFails(t *testing.T) {
	dir := t.TempDir()
	snapshotPath := filepath.Join(dir, SnapshotFileName)
	walPath := filepath.Join(dir, WALFileName)
	g := graph.New()
	if _, err := WriteSnapshot(snapshotPath, g, WriteOptions{}); err != nil {
		t.Fatalf("WriteSnapshot: %v", err)
	}

	_ = writeRepairTestWAL(t, walPath)
	walBytes := mustReadFile(t, walPath)
	walBytes[len(walBytes)-1] ^= 0xff
	mustWriteFile(t, walPath, walBytes)
	beforeWAL := bytes.Clone(walBytes)

	snapshotBytes := mustReadFile(t, snapshotPath)
	snapshotBytes[len(snapshotBytes)-1] ^= 0xff
	mustWriteFile(t, snapshotPath, snapshotBytes)
	beforeSnapshot := bytes.Clone(snapshotBytes)

	if _, err := RepairWAL(snapshotPath, walPath); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected snapshot checksum failure to block repair, got %v", err)
	}
	if got := mustReadFile(t, walPath); !bytes.Equal(got, beforeWAL) {
		t.Fatal("repair modified WAL even though snapshot checksum verification failed")
	}
	if got := mustReadFile(t, snapshotPath); !bytes.Equal(got, beforeSnapshot) {
		t.Fatal("repair modified the invalid snapshot")
	}
}

func TestRepairWALRefusesCorruptionBeforeLaterFrames(t *testing.T) {
	dir := t.TempDir()
	snapshotPath := filepath.Join(dir, SnapshotFileName)
	walPath := filepath.Join(dir, WALFileName)
	g := graph.New()
	if _, err := WriteSnapshot(snapshotPath, g, WriteOptions{}); err != nil {
		t.Fatalf("WriteSnapshot: %v", err)
	}

	firstFrameEnd := writeRepairTestWAL(t, walPath)
	walBytes := mustReadFile(t, walPath)
	walBytes[firstFrameEnd-1] ^= 0xff
	mustWriteFile(t, walPath, walBytes)
	before := bytes.Clone(walBytes)

	if _, err := RepairWAL(snapshotPath, walPath); !errors.Is(err, ErrCorruptWAL) {
		t.Fatalf("expected non-trailing corruption to be rejected, got %v", err)
	}
	if got := mustReadFile(t, walPath); !bytes.Equal(got, before) {
		t.Fatal("repair modified WAL with corruption before a later frame")
	}
}
