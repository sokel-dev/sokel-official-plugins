package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/sokel-dev/sokel-plugin-sdk/plugin"
)

type fileTestCtx struct {
	plugin.Ctx
	root    string
	uploads int
	body    string
}

func (c *fileTestCtx) Credential() map[string]string {
	return map[string]string{"path": c.root}
}

func (c *fileTestCtx) UploadReader(name, mediaType string, reader io.Reader) (*plugin.File, error) {
	c.uploads++
	body, err := io.ReadAll(reader)
	c.body = string(body)
	return &plugin.File{Name: name, Mime: mediaType}, err
}

func TestFileOperationsWithinCredentialRoot(t *testing.T) {
	root := t.TempDir()
	t.Setenv(mountRootEnv, root)
	ctx := &fileTestCtx{root: root}
	if err := os.Mkdir(filepath.Join(root, "incoming"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "incoming", "notes.txt")
	const body = "sample text"
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("incoming", filepath.Join(root, "inbox")); err != nil {
		t.Fatal(err)
	}

	listed, err := listDir(ctx, &ListDirIn{Dir: "inbox"})
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "inbox", "notes.txt")
	if listed.Count != 1 || listed.Entries[0].Path != alias || listed.Entries[0].Size != int64(len(body)) {
		t.Fatalf("listDir returned %+v", listed)
	}
	read, err := readFile(ctx, &ReadFileIn{Path: alias})
	if err != nil {
		t.Fatal(err)
	}
	if read.Size != len(body) || read.Name != "notes.txt" || ctx.uploads != 1 || ctx.body != body {
		t.Fatalf("readFile returned %+v, uploads=%d, body=%q", read, ctx.uploads, ctx.body)
	}
	moved, err := moveFile(ctx, &MoveFileIn{Path: alias, To: "processed/reports/"})
	if err != nil || !moved.OK || moved.To != filepath.Join(root, "processed", "reports", "notes.txt") {
		t.Fatalf("moveFile returned %+v, %v", moved, err)
	}
	deleted, err := deleteFile(ctx, &DeleteFileIn{Path: moved.To})
	if err != nil || !deleted.OK {
		t.Fatalf("deleteFile returned %+v, %v", deleted, err)
	}
	if _, err := os.Stat(moved.To); !os.IsNotExist(err) {
		t.Fatalf("deleted file: stat error=%v", err)
	}
}

func TestFileOperationsStayWithinCredentialRoot(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "workspace")
	t.Setenv(mountRootEnv, root)
	neighbor := filepath.Join(parent, "neighbor")
	for _, dir := range []string{root, neighbor} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("sample text"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join("..", "neighbor"), filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	ctx := &fileTestCtx{root: root}
	linked := filepath.Join("linked", "notes.txt")
	if _, err := readFile(ctx, &ReadFileIn{Path: linked}); err == nil || ctx.uploads != 0 {
		t.Fatalf("readFile did not enforce the credential boundary, err=%v uploads=%d", err, ctx.uploads)
	}
	if _, err := listDir(ctx, &ListDirIn{Dir: "linked"}); err == nil {
		t.Error("listDir did not enforce the credential boundary")
	}
	if _, err := moveFile(ctx, &MoveFileIn{Path: linked, To: "moved.txt"}); err == nil {
		t.Error("moveFile did not enforce the source boundary")
	}
	if _, err := moveFile(ctx, &MoveFileIn{Path: "notes.txt", To: "linked/processed/"}); err == nil {
		t.Error("moveFile did not enforce the destination boundary")
	}
	if _, err := deleteFile(ctx, &DeleteFileIn{Path: linked}); err == nil {
		t.Error("deleteFile did not enforce the credential boundary")
	}
	if _, err := os.Stat(filepath.Join(neighbor, "notes.txt")); err != nil {
		t.Fatalf("neighbor file was affected: %v", err)
	}
	if _, err := os.Stat(filepath.Join(neighbor, "processed")); !os.IsNotExist(err) {
		t.Fatalf("neighbor directory was affected: %v", err)
	}
}

func TestOperatorMountRestrictsCredentialDirectory(t *testing.T) {
	parent := t.TempDir()
	mount := filepath.Join(parent, "mount")
	workspace := filepath.Join(mount, "workspace")
	sibling := filepath.Join(parent, "mount-sibling")
	for _, dir := range []string{workspace, sibling} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(mount, "notes.txt"), []byte("sample text"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("workspace", filepath.Join(mount, "intake")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "mount-sibling"), filepath.Join(mount, "neighbor")); err != nil {
		t.Fatal(err)
	}
	t.Setenv(mountRootEnv, mount)
	for _, tc := range []struct{ path, want string }{
		{mount, mount}, {".", mount}, {workspace, workspace}, {" workspace ", workspace}, {"intake", filepath.Join(mount, "intake")},
	} {
		root, err := openWatchRoot(tc.path)
		if err != nil {
			t.Fatalf("open %q: %v", tc.path, err)
		}
		if name := filepath.Clean(root.Name()); name != tc.want {
			t.Errorf("open %q = %q, want %q", tc.path, name, tc.want)
		}
		root.Close()
	}
	for _, path := range []string{sibling, "../mount-sibling", "neighbor", "notes.txt"} {
		ctx := &fileTestCtx{root: path}
		if _, err := listDir(ctx, &ListDirIn{}); err == nil {
			t.Errorf("listDir accepted %q as a credential directory", path)
		}
		out, err := healthCheck(ctx, &HealthCheckIn{})
		if err != nil || out.OK {
			t.Errorf("healthCheck(%q) = %+v, %v", path, out, err)
		}
	}
	out, err := healthCheck(&fileTestCtx{root: "intake"}, &HealthCheckIn{})
	if err != nil || !out.OK || out.Path != filepath.Join(mount, "intake") {
		t.Fatalf("healthCheck accepted mount subdirectory: %+v, %v", out, err)
	}
}
