package compressfile

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// permissionBits is the permission part of the mode of the file at path.
func permissionBits(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return info.Mode().Perm()
}

// writeWithBits writes text to path and gives the file exactly bits,
// whatever the test process's umask.
func writeWithBits(t *testing.T, path string, text []byte, bits os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, text, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if err := os.Chmod(path, bits); err != nil {
		t.Fatalf("chmod %s: %v", path, err)
	}
}

// The test process's umask is 022 or tighter, never wider than what
// these inputs keep: a 0600 input written with 0666 less the umask would
// come out 0644.
func TestCompress_OutputTakesTheInputsPermissionBits(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		bits os.FileMode
	}{
		{"private.log", 0o600},
		{"shared.log", 0o644},
		{"group.log", 0o640},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			input := filepath.Join(dir, tc.name)
			writeWithBits(t, input, logText(50), tc.bits)
			output := input + ".zst"

			if _, err := Compress(context.Background(), Options{InputPath: input, OutputPath: output}); err != nil {
				t.Fatalf("Compress: %v", err)
			}
			if got := permissionBits(t, output); got != tc.bits {
				t.Errorf("output bits: got %#o, want %#o", got, tc.bits)
			}
		})
	}
}

func TestCompress_OutputOfAnExecutableInputIsNotExecutable(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	input := filepath.Join(dir, "run.log")
	writeWithBits(t, input, logText(50), 0o700)
	output := input + ".zst"

	if _, err := Compress(context.Background(), Options{InputPath: input, OutputPath: output}); err != nil {
		t.Fatalf("Compress: %v", err)
	}
	if got := permissionBits(t, output); got != 0o600 {
		t.Errorf("output bits: got %#o, want 0600", got)
	}
}

func TestCompress_OutputReplacedWithForceTakesTheInputsPermissionBits(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	input := filepath.Join(dir, "app.log")
	writeWithBits(t, input, logText(50), 0o600)
	output := input + ".zst"
	writeWithBits(t, output, []byte("old"), 0o644)

	if _, err := Compress(context.Background(), Options{InputPath: input, OutputPath: output, Overwrite: true}); err != nil {
		t.Fatalf("Compress: %v", err)
	}
	if got := permissionBits(t, output); got != 0o600 {
		t.Errorf("output bits: got %#o, want 0600", got)
	}
}
