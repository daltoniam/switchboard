package diagram_test

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/daltoniam/switchboard/browser"
	"github.com/daltoniam/switchboard/diagram"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newChromiumRenderer(t *testing.T) *diagram.ChromiumRenderer {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping browser render test in -short mode")
	}
	svc, err := browser.New(true)
	if err != nil {
		t.Skipf("playwright not available (%v); install with make ui-install", err)
	}
	renderer := diagram.NewChromiumRenderer(svc)
	t.Cleanup(func() {
		_ = renderer.Close()
		_ = svc.Close()
	})
	return renderer
}

func averageLuma(t *testing.T, data []byte) float64 {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	require.NoError(t, err)
	bounds := img.Bounds()
	var total float64
	var count int
	for y := bounds.Min.Y; y < bounds.Max.Y; y += 4 {
		for x := bounds.Min.X; x < bounds.Max.X; x += 4 {
			r, g, b, _ := img.At(x, y).RGBA()
			total += 0.299*float64(r>>8) + 0.587*float64(g>>8) + 0.114*float64(b>>8)
			count++
		}
	}
	return total / float64(count)
}

func TestChromiumRenderer_RendersBothThemesAndRejectsInvalidText(t *testing.T) {
	renderer := newChromiumRenderer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	source := "flowchart LR\n  A[Agent] -->|calls| B(display_mermaid)\n  B --> C{Valid?}\n  C -->|yes| D[PNG]\n  C -->|no| E[Errors]"

	light, err := renderer.Render(ctx, source, diagram.ThemeLight)
	require.NoError(t, err)
	cfg, err := png.DecodeConfig(bytes.NewReader(light.PNG))
	require.NoError(t, err)
	assert.Equal(t, cfg.Width, light.Width)
	assert.Equal(t, cfg.Height, light.Height)
	assert.Greater(t, light.Width, 200)

	dark, err := renderer.Render(ctx, source, diagram.ThemeDark)
	require.NoError(t, err)
	assert.Greater(t, averageLuma(t, light.PNG), 180.0, "light theme should be mostly light")
	assert.Less(t, averageLuma(t, dark.PNG), 90.0, "dark theme should be mostly dark")

	_, err = renderer.Render(ctx, "flowchart LR\n  A --> B\n  B --> {oops", diagram.ThemeLight)
	var verr *diagram.ValidationError
	require.ErrorAs(t, err, &verr)
	assert.NotEmpty(t, verr.Message)
	assert.Equal(t, 3, verr.Line)

	_, err = renderer.Render(ctx, "this is not mermaid", diagram.ThemeLight)
	require.ErrorAs(t, err, &verr)

	again, err := renderer.Render(ctx, "sequenceDiagram\n  Alice->>Bob: Hi\n  Bob-->>Alice: Hello", diagram.ThemeLight)
	require.NoError(t, err, "renderer must recover after validation errors")
	_, _, err = image.Decode(bytes.NewReader(again.PNG))
	require.NoError(t, err)

	if dir := os.Getenv("SWITCHBOARD_DIAGRAM_ARTIFACTS"); dir != "" {
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "light.png"), light.PNG, 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "dark.png"), dark.PNG, 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "sequence.png"), again.PNG, 0o644))
	}
}
