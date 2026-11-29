package main

import (
	"bufio"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cespare/xxhash/v2"
)

// A check with one worker reports results in the order the workers read the
// files, so its output shows the job order. The database is a map, so without
// the sort that order would be random.
//
// Validates: CT-012
func TestJobsAreReadInPathOrder(t *testing.T) {
	binPath := buildTestBinary(t)
	dir := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "db.json")

	db := &ChecksumDB{Checksums: map[string]FileEntry{}}
	var want []string
	for _, sub := range []string{"b", "a", "c/d"} {
		for i := 0; i < 15; i++ {
			// Missing files: the check reports each one as it reads it.
			path := filepath.Join(dir, sub, "f"+string(rune('a'+i))+".bin")
			db.Checksums[path] = FileEntry{Checksum: uint64(i + 1)}
			want = append(want, path)
		}
	}
	sort.Strings(want)
	if err := saveChecksumDB(dbPath, db, false); err != nil {
		t.Fatal(err)
	}

	out, _ := hermeticCommand(t, binPath, "-mode", "check", "-workers", "1", "-db", dbPath).CombinedOutput()

	var got []string
	for _, line := range strings.Split(string(out), "\n") {
		if path, ok := strings.CutPrefix(line, "File missing: "); ok {
			got = append(got, path)
		}
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("read order:\n%s\nwant path order:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Validates: CT-014
func TestWalkHashesASymlinkedFilesTarget(t *testing.T) {
	binPath := buildTestBinary(t)
	outside := t.TempDir()
	dir := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "db.json")

	content := []byte("the target's content")
	target := filepath.Join(outside, "target.bin")
	writeTestFile(t, target, content)
	link := filepath.Join(dir, "link.bin")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	if out, err := hermeticCommand(t, binPath, "-mode", "add-missing", "-db", dbPath, dir).CombinedOutput(); err != nil {
		t.Fatalf("add-missing: %v\n%s", err, out)
	}

	entries := readDB(t, dbPath)
	entry, ok := entries[link]
	if !ok {
		t.Fatalf("no entry for the link %s; entries: %v", link, entries)
	}
	if entry.Checksum != xxhash.Sum64(content) {
		t.Errorf("link checksum %d, want the target's %d", entry.Checksum, xxhash.Sum64(content))
	}
	if entry.Size != int64(len(content)) {
		t.Errorf("link size %d, want the target's %d", entry.Size, len(content))
	}
	if len(entries) != 1 {
		t.Errorf("entries %v, want only the link (the target is outside the walk)", entries)
	}
}

// interruptedRun starts a run with one worker over a database whose second
// file, in path order, is a FIFO: opening it blocks the worker until the test
// opens the other end, which tells the test the run is in the middle of its
// job list. The test then sends sig, waits for the run to say it is
// finishing, releases the FIFO and waits for the run to exit.
func interruptedRun(t *testing.T, sig syscall.Signal, args ...string) (output string) {
	t.Helper()

	binPath := buildTestBinary(t)
	fifo := args[len(args)-1]
	args = args[:len(args)-1]

	cmd := hermeticCommand(t, binPath, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	lines := make(chan string, 100)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		close(lines)
		exited <- cmd.Wait()
	}()
	t.Cleanup(func() { _ = cmd.Process.Kill() })

	limit := time.After(30 * time.Second)
	opened := make(chan *os.File, 1)
	go func() {
		w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
		if err != nil {
			t.Errorf("open the FIFO: %v", err)
			return
		}
		opened <- w
	}()

	var all []string
	var writer *os.File
	select {
	case writer = <-opened:
	case <-limit:
		t.Fatal("the run never opened the FIFO")
	}
	if err := cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	for finishing := false; !finishing; {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatalf("the run ended before acknowledging the signal:\n%s", strings.Join(all, "\n"))
			}
			all = append(all, line)
			finishing = strings.Contains(line, "Interrupt signal received")
		case <-limit:
			t.Fatalf("no acknowledgement of the signal:\n%s", strings.Join(all, "\n"))
		}
	}
	// End of file for the worker: the FIFO reads as empty.
	writer.Close()

	for line := range lines {
		all = append(all, line)
	}
	select {
	case <-exited:
	case <-limit:
		t.Fatal("the run did not exit after the signal")
	}
	return strings.Join(all, "\n")
}

// signalTree writes a database of one changed file ("a.bin"), a FIFO
// ("b.fifo") and files after them in path order, and returns the paths.
func signalTree(t *testing.T) (dir, dbPath, changed, fifo string, changedContent []byte) {
	t.Helper()

	dir = t.TempDir()
	dbPath = filepath.Join(t.TempDir(), "db.json")
	db := &ChecksumDB{Checksums: map[string]FileEntry{}}

	changed = filepath.Join(dir, "a.bin")
	changedContent = []byte("edited after it was recorded")
	writeTestFile(t, changed, changedContent)
	// A different size than now: an edit, which update accepts.
	db.Checksums[changed] = FileEntry{Checksum: 1, Size: 3, ModTime: 1}

	fifo = filepath.Join(dir, "b.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	db.Checksums[fifo] = FileEntry{Checksum: xxhash.Sum64(nil)}

	for i := 0; i < 50; i++ {
		path := filepath.Join(dir, "c", strings.Repeat("x", i+1)+".bin")
		content := []byte(path)
		writeTestFile(t, path, content)
		db.Checksums[path] = FileEntry{Checksum: xxhash.Sum64(content), Size: int64(len(content))}
	}
	if err := saveChecksumDB(dbPath, db, false); err != nil {
		t.Fatal(err)
	}
	return dir, dbPath, changed, fifo, changedContent
}

// Validates: CT-038
func TestSignalSavesTheDatabaseOfAWritingMode(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			_, dbPath, changed, fifo, content := signalTree(t)

			out := interruptedRun(t, sig, "-mode", "update", "-workers", "1", "-db", dbPath, fifo)

			entry := readDB(t, dbPath)[changed]
			if entry.Checksum != xxhash.Sum64(content) {
				t.Errorf("the update read before the signal was not saved: entry %+v\n%s", entry, out)
			}
		})
	}
}

// Validates: CT-038
func TestSignalMarksASyncReportPartial(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			dir, dbPath, _, fifo, _ := signalTree(t)
			reportPath := filepath.Join(t.TempDir(), "scan.json")

			out := interruptedRun(t, sig, "-mode", "sync", "-workers", "1", "-db", dbPath, "-scan-report", reportPath, dir, fifo)

			report, err := loadScanReport(reportPath)
			if err != nil {
				t.Fatalf("no scan report: %v\n%s", err, out)
			}
			if !report.Partial {
				t.Errorf("an interrupted sync's report is not partial\n%s", out)
			}
			if err := verifyScanReport(report, dbPath, false); err == nil {
				t.Error("apply would accept the interrupted sync's report")
			}
		})
	}
}
