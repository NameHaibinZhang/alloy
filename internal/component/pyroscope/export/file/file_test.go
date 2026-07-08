package file

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/pyroscope"
	"github.com/grafana/alloy/internal/util"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/stretchr/testify/require"
)

func newTestComponent(t *testing.T, path string) *Component {
	t.Helper()
	c, err := New(component.Options{
		ID:            "pyroscope.export.file.test",
		Logger:        util.TestAlloyLogger(t).Slog(),
		OnStateChange: func(e component.Exports) {},
	}, Arguments{Path: path})
	require.NoError(t, err)
	return c
}

// gunzip decompresses gzip data for verification.
func gunzip(t *testing.T, data []byte) []byte {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(data))
	require.NoError(t, err)
	out, err := io.ReadAll(r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	return out
}

// readSingleFile asserts exactly one file exists in dir and returns its name and content.
func readSingleFile(t *testing.T, dir string) (string, []byte) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "expected exactly one output file")
	content, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
	require.NoError(t, err)
	return entries[0].Name(), content
}

func TestAppend_WritesGzippedProfile(t *testing.T) {
	dir := t.TempDir()
	c := newTestComponent(t, dir)

	rawProfile := []byte("this is a fake pprof profile payload")
	lbls := labels.FromStrings(pyroscope.LabelName, "process_cpu", "service_name", "app")

	err := c.Appender().Append(context.Background(), lbls, []*pyroscope.RawSample{
		{RawProfile: rawProfile},
	})
	require.NoError(t, err)

	name, content := readSingleFile(t, dir)
	require.True(t, strings.HasSuffix(name, ".pprof.gz"), "file should end with .pprof.gz, got %q", name)
	require.Equal(t, rawProfile, gunzip(t, content))
}

func TestAppendIngest_WritesGzippedProfile(t *testing.T) {
	dir := t.TempDir()
	c := newTestComponent(t, dir)

	rawBody := []byte("ingested pprof body bytes")
	u, _ := url.Parse("http://localhost/ingest")
	profile := &pyroscope.IncomingProfile{
		RawBody: rawBody,
		URL:     u,
		Labels:  labels.FromStrings(pyroscope.LabelName, "memory", "service_name", "svc"),
	}

	err := c.Appender().AppendIngest(context.Background(), profile)
	require.NoError(t, err)

	name, content := readSingleFile(t, dir)
	require.True(t, strings.HasSuffix(name, ".pprof.gz"))
	require.Equal(t, rawBody, gunzip(t, content))
}

func TestAppend_CreatesDirectory(t *testing.T) {
	base := t.TempDir()
	// Nested path that does not exist yet.
	dir := filepath.Join(base, "nested", "profiles")
	c := newTestComponent(t, dir)

	_, err := os.Stat(dir)
	require.True(t, os.IsNotExist(err), "directory should not exist before append")

	lbls := labels.FromStrings(pyroscope.LabelName, "process_cpu", "service_name", "app")
	err = c.Appender().Append(context.Background(), lbls, []*pyroscope.RawSample{
		{RawProfile: []byte("data")},
	})
	require.NoError(t, err)

	info, err := os.Stat(dir)
	require.NoError(t, err)
	require.True(t, info.IsDir())
}

func TestAppend_FileNameFormat(t *testing.T) {
	dir := t.TempDir()
	c := newTestComponent(t, dir)

	lbls := labels.FromStrings(pyroscope.LabelName, "cpu", "service_name", "app")
	err := c.Appender().Append(context.Background(), lbls, []*pyroscope.RawSample{
		{RawProfile: []byte("data")},
	})
	require.NoError(t, err)

	name, _ := readSingleFile(t, dir)
	// Expected format: {profile_type}_{labels_hash}_{timestamp}.pprof.gz
	base := strings.TrimSuffix(name, ".pprof.gz")
	parts := strings.Split(base, "_")
	require.Len(t, parts, 3, "file name should have 3 parts separated by '_': %q", name)
	require.Equal(t, "cpu", parts[0], "unexpected profile type in %q", name)
	require.NotEmpty(t, parts[1], "labels hash part must not be empty")
	require.NotEmpty(t, parts[2], "timestamp part must not be empty")
}

func TestAppend_MultipleSamplesProduceMultipleFiles(t *testing.T) {
	dir := t.TempDir()
	c := newTestComponent(t, dir)

	lbls := labels.FromStrings(pyroscope.LabelName, "process_cpu", "service_name", "app")
	err := c.Appender().Append(context.Background(), lbls, []*pyroscope.RawSample{
		{RawProfile: []byte("sample-1")},
		{RawProfile: []byte("sample-2")},
		{RawProfile: []byte("sample-3")},
	})
	require.NoError(t, err)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 3, "each sample should produce an independent file")
}

func TestValidate(t *testing.T) {
	require.Error(t, (&Arguments{Path: ""}).Validate())
	require.Error(t, (&Arguments{Path: "   "}).Validate())
	require.NoError(t, (&Arguments{Path: "/tmp/profiles"}).Validate())
}
