package changes

import (
	"strings"
	"testing"
)

const sampleDiff = `diff --git a/stacks/page.yaml b/stacks/page.yaml
index 1111111..2222222 100644
--- a/stacks/page.yaml
+++ b/stacks/page.yaml
@@ -1,4 +1,4 @@ services:
 services:
   web:
-    image: traefik/whoami:v1.10.0
+    image: traefik/whoami:v1.12.0
     port: 80
diff --git a/README.md b/README.md
new file mode 100644
index 0000000..3333333
--- /dev/null
+++ b/README.md
@@ -0,0 +1,2 @@
+# Page
+Deals.
\ No newline at end of file
diff --git a/old.txt b/old.txt
deleted file mode 100644
--- a/old.txt
+++ /dev/null
@@ -1 +0,0 @@
-gone
diff --git a/a.txt b/b.txt
similarity index 100%
rename from a.txt
rename to b.txt
diff --git a/logo.png b/logo.png
new file mode 100644
Binary files /dev/null and b/logo.png differ
`

func TestADiffIsReadFileByFile(t *testing.T) {
	files := ParseDiff(sampleDiff, 1000)
	if len(files) != 5 {
		t.Fatalf("%d files: %+v", len(files), files)
	}
	f := files[0]
	if f.Path != "stacks/page.yaml" || f.Status != "modified" || f.Added != 1 || f.Removed != 1 || len(f.Hunks) != 1 {
		t.Fatalf("the stack: %+v", f)
	}
	h := f.Hunks[0]
	if h.Header != "services:" || len(h.Lines) != 5 {
		t.Fatalf("its hunk: %+v", h)
	}
	if l := h.Lines[2]; l.Kind != "del" || l.Old != 3 || l.New != 0 || !strings.Contains(l.Text, "v1.10.0") {
		t.Errorf("the removed line: %+v", l)
	}
	if l := h.Lines[3]; l.Kind != "add" || l.New != 3 || l.Old != 0 || !strings.Contains(l.Text, "v1.12.0") {
		t.Errorf("the added line: %+v", l)
	}
	if l := h.Lines[4]; l.Kind != "same" || l.Old != 4 || l.New != 4 || l.Text != "    port: 80" {
		t.Errorf("the line after: %+v", l)
	}
	if f := files[1]; f.Path != "README.md" || f.Status != "added" || f.Added != 2 || len(f.Hunks[0].Lines) != 2 {
		t.Errorf("a new file, without Git's note on its last line: %+v", f)
	}
	if f := files[2]; f.Path != "old.txt" || f.Status != "removed" || f.Removed != 1 {
		t.Errorf("a removed file keeps its name: %+v", f)
	}
	if f := files[3]; f.Path != "b.txt" || f.OldPath != "a.txt" || f.Status != "renamed" || len(f.Hunks) != 0 {
		t.Errorf("a renamed file: %+v", f)
	}
	if f := files[4]; !f.Binary || f.Status != "added" || len(f.Hunks) != 0 {
		t.Errorf("a picture: %+v", f)
	}
}

// A long diff is cut, and says so; the counts stay right.
func TestALongDiffIsCut(t *testing.T) {
	files := ParseDiff(sampleDiff, 3)
	if f := files[0]; !f.Cut || len(f.Hunks[0].Lines) != 3 || f.Added != 1 || f.Removed != 1 {
		t.Errorf("the first file: %+v", f)
	}
	if f := files[1]; !f.Cut || len(f.Hunks) != 0 || f.Added != 2 {
		t.Errorf("the next one: %+v", f)
	}
	if got := ParseDiff("", 10); len(got) != 0 {
		t.Errorf("an empty diff: %+v", got)
	}
}
