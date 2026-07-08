// Package file provides a pyroscope.export.file component that writes
// profiling data to local gzip-compressed pprof files.
package file

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/pyroscope"
	"github.com/grafana/alloy/internal/component/pyroscope/write/debuginfo"
	"github.com/grafana/alloy/internal/component/pyroscope/write/debuginfoclient"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/prometheus/prometheus/model/labels"
)

func init() {
	component.Register(component.Registration{
		Name:      "pyroscope.export.file",
		Stability: featuregate.StabilityExperimental,
		Args:      Arguments{},
		Exports:   Exports{},
		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			return New(opts, args.(Arguments))
		},
	})
}

// Arguments configures the pyroscope.export.file component.
type Arguments struct {
	// Path is the output directory where pprof.gz files are written.
	Path string `alloy:"path,attr"`
}

// Validate implements syntax.Validator.
func (a *Arguments) Validate() error {
	if strings.TrimSpace(a.Path) == "" {
		return fmt.Errorf("path must not be empty")
	}
	return nil
}

// Exports holds values which are exported by the pyroscope.export.file component.
type Exports struct {
	Receiver pyroscope.Appendable `alloy:"receiver,attr"`
}

// Component implements the pyroscope.export.file component.
type Component struct {
	opts component.Options

	mut  sync.RWMutex
	path string

	// seq guarantees unique file names when multiple profiles share the same
	// timestamp and labels hash.
	seq atomic.Uint64
}

var (
	_ component.Component  = (*Component)(nil)
	_ pyroscope.Appendable = (*Component)(nil)
	_ pyroscope.Appender   = (*Component)(nil)
)

// New creates a new pyroscope.export.file component.
func New(o component.Options, args Arguments) (*Component, error) {
	c := &Component{
		opts: o,
	}

	// Immediately export the receiver.
	o.OnStateChange(Exports{Receiver: c})

	if err := c.Update(args); err != nil {
		return nil, err
	}

	return c, nil
}

// Run implements component.Component.
func (c *Component) Run(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

// Update implements component.Component.
func (c *Component) Update(args component.Arguments) error {
	newArgs := args.(Arguments)

	c.mut.Lock()
	defer c.mut.Unlock()
	c.path = newArgs.Path

	c.opts.OnStateChange(Exports{Receiver: c})
	return nil
}

// Appender satisfies the pyroscope.Appendable interface.
func (c *Component) Appender() pyroscope.Appender {
	return c
}

// Append satisfies the pyroscope.Appender interface. Each sample's raw pprof
// profile is written as an independent gzip-compressed file.
func (c *Component) Append(_ context.Context, lbls labels.Labels, samples []*pyroscope.RawSample) error {
	profileType := lbls.Get(pyroscope.LabelName)
	labelsHash := lbls.Hash()

	for _, sample := range samples {
		if len(sample.RawProfile) == 0 {
			continue
		}
		filename := c.fileName(profileType, labelsHash)
		if err := c.writeGzipFile(filename, sample.RawProfile); err != nil {
			return err
		}
	}
	return nil
}

// AppendIngest satisfies the pyroscope.Appender interface. The incoming
// profile's raw body is written as a gzip-compressed file.
func (c *Component) AppendIngest(_ context.Context, profile *pyroscope.IncomingProfile) error {
	if len(profile.RawBody) == 0 {
		return nil
	}

	profileType := profile.Labels.Get(pyroscope.LabelName)
	labelsHash := profile.Labels.Hash()

	filename := c.fileName(profileType, labelsHash)
	return c.writeGzipFile(filename, profile.RawBody)
}

// fileName builds the output file path in the form
// {profile_type}_{labels_hash}_{timestamp}.pprof.gz.
func (c *Component) fileName(profileType string, labelsHash uint64) string {
	c.mut.RLock()
	dir := c.path
	c.mut.RUnlock()

	profileType = sanitize(profileType)
	if profileType == "" {
		profileType = "profile"
	}
	name := fmt.Sprintf("%s_%016x_%d-%d.pprof.gz", profileType, labelsHash, time.Now().UnixNano(), c.seq.Add(1))
	return filepath.Join(dir, name)
}

// writeGzipFile writes data as a gzip-compressed file, creating the target
// directory if it does not exist.
func (c *Component) writeGzipFile(filename string, data []byte) error {
	dir := filepath.Dir(filename)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("failed to create output directory %q: %w", dir, err)
	}

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(data); err != nil {
		_ = gz.Close()
		return fmt.Errorf("failed to gzip profile data: %w", err)
	}
	if err := gz.Close(); err != nil {
		return fmt.Errorf("failed to finalize gzip stream: %w", err)
	}

	if err := os.WriteFile(filename, buf.Bytes(), 0o644); err != nil {
		return fmt.Errorf("failed to write profile file %q: %w", filename, err)
	}

	c.opts.Logger.Debug("wrote pprof profile to file", "file", filename, "bytes", buf.Len())
	return nil
}

// Upload satisfies the debuginfo.Appender interface. This component does not
// support debuginfo uploads.
func (c *Component) Upload(_ debuginfo.UploadJob) {}

// DebugInfoClients satisfies the debuginfo.Appender interface.
func (c *Component) DebugInfoClients() []*debuginfoclient.Client {
	return nil
}

// sanitize replaces characters that are unsafe for file names.
func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '-', r == '.':
			return r
		default:
			return '-'
		}
	}, s)
}
