package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/kbinani/screenshot"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/image/draw"
)

// lastShot maps screenshot pixels back to real screen pixels for the mouse tools.
var lastShot struct {
	sync.Mutex
	ok      bool
	originX int
	originY int
	scale   float64 // screenshot px / screen px
}

type ScreenshotIn struct {
	Monitor     int    `json:"monitor,omitempty" jsonschema:"0 = all monitors (default), 1 = primary, 2 = next"`
	WindowTitle string `json:"window_title,omitempty" jsonschema:"capture only the first window whose title contains this, e.g. Visual Studio Code"`
	MaxWidth    int    `json:"max_width,omitempty" jsonschema:"shrink to this width (default 1280)"`
	Quality     int    `json:"quality,omitempty" jsonschema:"JPEG quality 1-100 (default 60)"`
	HideInChat  bool   `json:"hide_in_chat,omitempty" jsonschema:"don't show it in the user's VS Code chat"`
}

type Point struct {
	X      int    `json:"x" jsonschema:"x in the last screenshot's pixels (or real screen pixels with coords=screen)"`
	Y      int    `json:"y"`
	Coords string `json:"coords,omitempty" jsonschema:"screenshot (default when a screenshot exists) or screen"`
}
type ClickIn struct {
	X      *int   `json:"x,omitempty" jsonschema:"omit x and y to click where the mouse is"`
	Y      *int   `json:"y,omitempty"`
	Coords string `json:"coords,omitempty" jsonschema:"screenshot (default when a screenshot exists) or screen"`
	Button string `json:"button,omitempty" jsonschema:"left (default), right or middle"`
	Clicks int    `json:"clicks,omitempty" jsonschema:"2 for double-click"`
}
type DragIn struct {
	X      int    `json:"x"`
	Y      int    `json:"y"`
	ToX    int    `json:"to_x"`
	ToY    int    `json:"to_y"`
	Coords string `json:"coords,omitempty"`
}
type ScrollIn struct {
	Amount int    `json:"amount" jsonschema:"wheel notches: positive scrolls up, negative down"`
	X      *int   `json:"x,omitempty"`
	Y      *int   `json:"y,omitempty"`
	Coords string `json:"coords,omitempty"`
}
type TypeIn struct {
	Text string `json:"text" jsonschema:"text to type into whatever has focus (any language)"`
}
type KeysIn struct {
	Keys []string `json:"keys" jsonschema:"one key or a combo pressed together: [enter], [ctrl,c], [win,r], [alt,tab], [ctrl,shift,esc]"`
}
type WindowIn struct {
	Title string `json:"title" jsonschema:"part of the window title"`
}

func (a *App) toScreen(x, y int, coords string) (int, int) {
	lastShot.Lock()
	defer lastShot.Unlock()
	if coords == "screen" || !lastShot.ok {
		return x, y
	}
	return lastShot.originX + int(float64(x)/lastShot.scale+0.5), lastShot.originY + int(float64(y)/lastShot.scale+0.5)
}

func (a *App) addScreenTools() {
	addTool(a, "screen_info", "Monitors with their positions and sizes in real pixels.", permRead,
		func(ctx context.Context, in NoArgs) (any, error) {
			n := screenshot.NumActiveDisplays()
			out := []map[string]int{}
			for i := 0; i < n; i++ {
				b := screenshot.GetDisplayBounds(i)
				out = append(out, map[string]int{"monitor": i + 1, "x": b.Min.X, "y": b.Min.Y, "width": b.Dx(), "height": b.Dy()})
			}
			return map[string]any{"monitors": out}, nil
		})
	addTool(a, "screenshot", "Capture the screen, one monitor, or one window. It also appears in the user's Hark chat. "+
		"Mouse tools then take coordinates in this image's pixels.", permScreen,
		func(ctx context.Context, in ScreenshotIn) (any, error) {
			var rect image.Rectangle
			label := "screen"
			switch {
			case in.WindowTitle != "":
				r, title, err := windowRect(in.WindowTitle)
				if err != nil {
					return nil, err
				}
				rect, label = r, title
			case in.Monitor > 0:
				if in.Monitor > screenshot.NumActiveDisplays() {
					return nil, errf("there are only %d monitors", screenshot.NumActiveDisplays())
				}
				rect, label = screenshot.GetDisplayBounds(in.Monitor-1), fmt.Sprintf("monitor %d", in.Monitor)
			default:
				n := screenshot.NumActiveDisplays()
				if n == 0 {
					return nil, errf("no display found (is this a headless session?)")
				}
				for i := 0; i < n; i++ {
					rect = rect.Union(screenshot.GetDisplayBounds(i))
				}
			}
			img, err := screenshot.CaptureRect(rect)
			if err != nil {
				return nil, errf("capture failed: %v", err)
			}
			maxW := in.MaxWidth
			if maxW <= 0 {
				maxW = 1280
			}
			var out image.Image = img
			scale := 1.0
			if img.Bounds().Dx() > maxW {
				scale = float64(maxW) / float64(img.Bounds().Dx())
				dst := image.NewRGBA(image.Rect(0, 0, maxW, int(float64(img.Bounds().Dy())*scale+0.5)))
				draw.CatmullRom.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Over, nil)
				out = dst
			}
			q := in.Quality
			if q <= 0 || q > 100 {
				q = 60
			}
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: q}); err != nil {
				return nil, err
			}
			lastShot.Lock()
			lastShot.ok, lastShot.originX, lastShot.originY, lastShot.scale = true, rect.Min.X, rect.Min.Y, scale
			lastShot.Unlock()
			if !in.HideInChat {
				name := fmt.Sprintf("shot-%s-%s.jpg", time.Now().Format("20060102-150405"), randomString(3))
				if os.WriteFile(filepath.Join(mediaDir(), name), buf.Bytes(), 0o600) == nil {
					a.bridge.Add(Event{Role: "image", Text: "Screenshot of " + label, Media: name})
				}
			}
			info := fmt.Sprintf("Screenshot of %s: %dx%d (real area %dx%d at %d,%d). Mouse tools take coordinates in this image's pixels.",
				label, out.Bounds().Dx(), out.Bounds().Dy(), rect.Dx(), rect.Dy(), rect.Min.X, rect.Min.Y)
			return &mcp.CallToolResult{Content: []mcp.Content{
				&mcp.ImageContent{Data: buf.Bytes(), MIMEType: "image/jpeg"},
				&mcp.TextContent{Text: info},
			}}, nil
		})

	addTool(a, "mouse_move", "Move the mouse to a point.", permInput,
		func(ctx context.Context, in Point) (any, error) {
			x, y := a.toScreen(in.X, in.Y, in.Coords)
			return map[string]any{"screen_x": x, "screen_y": y}, mouseMove(x, y)
		})
	addTool(a, "mouse_click", "Click at a point (or where the mouse is). clicks=2 double-clicks; button left, right or middle.", permInput,
		func(ctx context.Context, in ClickIn) (any, error) {
			if in.X != nil && in.Y != nil {
				x, y := a.toScreen(*in.X, *in.Y, in.Coords)
				if err := mouseMove(x, y); err != nil {
					return nil, err
				}
				time.Sleep(40 * time.Millisecond)
			}
			btn := in.Button
			if btn == "" {
				btn = "left"
			}
			n := in.Clicks
			if n <= 0 {
				n = 1
			}
			return map[string]any{"clicked": btn, "times": n}, mouseClick(btn, n)
		})
	addTool(a, "mouse_drag", "Press at one point, drag to another, release.", permInput,
		func(ctx context.Context, in DragIn) (any, error) {
			x1, y1 := a.toScreen(in.X, in.Y, in.Coords)
			x2, y2 := a.toScreen(in.ToX, in.ToY, in.Coords)
			return map[string]any{"from": []int{x1, y1}, "to": []int{x2, y2}}, mouseDrag(x1, y1, x2, y2)
		})
	addTool(a, "mouse_scroll", "Scroll the mouse wheel, optionally at a point.", permInput,
		func(ctx context.Context, in ScrollIn) (any, error) {
			if in.X != nil && in.Y != nil {
				x, y := a.toScreen(*in.X, *in.Y, in.Coords)
				if err := mouseMove(x, y); err != nil {
					return nil, err
				}
			}
			return map[string]any{"scrolled": in.Amount}, mouseScroll(in.Amount)
		})
	addTool(a, "type_text", "Type text into whatever has focus. Any language and emoji work.", permInput,
		func(ctx context.Context, in TypeIn) (any, error) {
			return map[string]any{"typed": len([]rune(in.Text))}, typeText(in.Text)
		})
	addTool(a, "press_keys", "Press a key or a key combination together.", permInput,
		func(ctx context.Context, in KeysIn) (any, error) {
			if len(in.Keys) == 0 {
				return nil, errf("no keys given")
			}
			return map[string]any{"pressed": strings.Join(in.Keys, "+")}, pressKeys(in.Keys)
		})
	addTool(a, "list_windows", "Open windows: title, process, position, size, whether minimized or focused.", permRead,
		func(ctx context.Context, in NoArgs) (any, error) {
			w, err := listWindows()
			return map[string]any{"windows": w}, err
		})
	addTool(a, "focus_window", "Bring the first window whose title contains this text to the front.", permInput,
		func(ctx context.Context, in WindowIn) (any, error) {
			title, err := focusWindow(in.Title)
			return map[string]any{"focused": title}, err
		})
}
