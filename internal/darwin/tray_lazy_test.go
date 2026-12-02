//go:build darwin && !ios

package darwin

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/egoist/mygo/internal/platform"
)

func testPNG(t *testing.T, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.SetNRGBA(0, 0, c)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func setupTrayTest(tb testing.TB) (*Backend, *tray) {
	tb.Helper()
	load()
	registerMenuTarget()
	initLazyTrayHooks()
	b := New()
	var btn id
	withPool(func() {
		btn = retain(msgInitRect(send(class("NSButton"), "alloc"), sel("initWithFrame:"), NSRect{Size: NSSize{Width: 40, Height: 22}}))
	})
	tr := &tray{b: b, button: btn, owner: newOwner()}
	lazyTrayOwners[tr.owner] = tr
	tb.Cleanup(func() {
		tr.SetMenu(nil)
		delete(lazyTrayOwners, tr.owner)
		release(tr.button)
	})
	return b, tr
}

// TestTrayLazyMenuHydration checks that a macOS tray defers building its
// NSMenuItem/NSView tree and its submenus until AppKit asks via
// menuNeedsUpdate:, skips rebuilding on clean reopen, and cleans up on
// SetMenu(nil) and Destroy.
func TestTrayLazyMenuHydration(t *testing.T) {
	_, tr := setupTrayTest(t)

	menu := &platform.Menu{Items: []*platform.MenuItem{
		{ID: 1001, Label: "Status: idle", Visible: true, Enabled: true, KeepOpen: true},
		{ID: 1002, Label: "Nodes", Visible: true, Enabled: true, Submenu: &platform.Menu{
			Items: []*platform.MenuItem{
				{ID: 1003, Label: "Tokyo 01", Badge: "32 ms", Visible: true, Enabled: true, KeepOpen: true},
			},
		}},
	}}

	// Setting the menu while closed builds no NSMenuItems or submenus.
	tr.SetMenu(menu)
	if tr.lazyMenu == 0 {
		t.Fatal("lazyMenu not created")
	}
	if got := sendInt(tr.lazyMenu, "numberOfItems"); got != 0 {
		t.Fatalf("closed tray menu eagerly built %d items", got)
	}
	if len(itemsByID[1001]) != 0 || len(itemsByID[1003]) != 0 {
		t.Fatalf("closed tray menu tracked native items: %d %d", len(itemsByID[1001]), len(itemsByID[1003]))
	}

	// Replacing the menu repeatedly while closed stays completely lazy.
	tr.SetMenu(&platform.Menu{Items: []*platform.MenuItem{
		{ID: 1001, Label: "Status: ready", Visible: true, Enabled: true, KeepOpen: true},
		{ID: 1002, Label: "Nodes", Visible: true, Enabled: true, Submenu: &platform.Menu{
			Items: []*platform.MenuItem{
				{ID: 1003, Label: "Tokyo 01", Badge: "32 ms", Visible: true, Enabled: true, KeepOpen: true},
			},
		}},
	}})
	if got := sendInt(tr.lazyMenu, "numberOfItems"); got != 0 {
		t.Fatalf("second closed SetMenu built %d items", got)
	}

	// Opening the root menu via menuNeedsUpdate: hydrates top-level items,
	// leaving submenus deferred until their own menuNeedsUpdate:.
	delegate := send(tr.lazyMenu, "delegate")
	send(delegate, "menuNeedsUpdate:", uintptr(tr.lazyMenu))
	send(delegate, "menuWillOpen:", uintptr(tr.lazyMenu))
	if got := sendInt(tr.lazyMenu, "numberOfItems"); got != 2 {
		t.Fatalf("root menu items after menuNeedsUpdate: = %d, want 2", got)
	}
	if len(itemsByID[1001]) != 1 {
		t.Fatalf("root item not tracked after hydration: %d", len(itemsByID[1001]))
	}
	if len(itemsByID[1003]) != 0 {
		t.Fatalf("submenu eagerly built before submenu menuNeedsUpdate: (%d items)", len(itemsByID[1003]))
	}

	subItem := send(tr.lazyMenu, "itemAtIndex:", 1)
	subMenu := send(subItem, "submenu")
	if subMenu == 0 {
		t.Fatal("submenu missing")
	}
	if got := sendInt(subMenu, "numberOfItems"); got != 0 {
		t.Fatalf("lazy submenu has %d items before open", got)
	}

	// Opening the submenu hydrates its items on demand.
	send(delegate, "menuNeedsUpdate:", uintptr(subMenu))
	if got := sendInt(subMenu, "numberOfItems"); got != 1 {
		t.Fatalf("submenu items after menuNeedsUpdate: = %d, want 1", got)
	}
	if len(itemsByID[1003]) != 1 {
		t.Fatalf("submenu item not tracked after submenu hydration: %d", len(itemsByID[1003]))
	}

	// Closing and reopening without changes reuses the hydrated NSMenuItems.
	firstBefore := send(tr.lazyMenu, "itemAtIndex:", 0)
	send(delegate, "menuDidClose:", uintptr(tr.lazyMenu))
	if tr.menuOpen {
		t.Fatal("menuOpen still true after menuDidClose:")
	}
	send(delegate, "menuNeedsUpdate:", uintptr(tr.lazyMenu))
	if firstAfter := send(tr.lazyMenu, "itemAtIndex:", 0); firstAfter != firstBefore {
		t.Fatal("clean reopen unnecessarily rebuilt NSMenuItems")
	}

	// SetMenu(nil) clears tracking and detaches the menu.
	tr.SetMenu(nil)
	if tr.lazyMenu != 0 || len(itemsByID[1001]) != 0 || len(itemsByID[1003]) != 0 {
		t.Fatalf("SetMenu(nil) left state: lazyMenu=%v items=%d/%d", tr.lazyMenu, len(itemsByID[1001]), len(itemsByID[1003]))
	}
}

// TestTrayLazyUpdateMenuItem checks that UpdateMenuItem patches pending items
// (including inside unhydrated submenus) without touching AppKit while closed,
// and updates live items in place while open.
func TestTrayLazyUpdateMenuItem(t *testing.T) {
	b, tr := setupTrayTest(t)

	tr.SetMenu(&platform.Menu{Items: []*platform.MenuItem{
		{ID: 2001, Label: "Idle", Visible: true, Enabled: true},
		{ID: 2002, Label: "Group", Visible: true, Enabled: true, Submenu: &platform.Menu{
			Items: []*platform.MenuItem{
				{ID: 2003, Label: "Node A", Badge: "99 ms", Visible: true, Enabled: true},
			},
		}},
	}})

	// Update both root and submenu items before the tray menu ever opens.
	b.UpdateMenuItem(&platform.MenuItem{ID: 2001, Label: "Connected", Visible: true, Enabled: true})
	b.UpdateMenuItem(&platform.MenuItem{ID: 2003, Label: "Node A", Badge: "18 ms", Visible: true, Enabled: true})
	if got := sendInt(tr.lazyMenu, "numberOfItems"); got != 0 {
		t.Fatalf("UpdateMenuItem while closed built %d items", got)
	}

	// Hydrate root + submenu and confirm both reflect the latest updates.
	delegate := send(tr.lazyMenu, "delegate")
	send(delegate, "menuNeedsUpdate:", uintptr(tr.lazyMenu))
	send(delegate, "menuWillOpen:", uintptr(tr.lazyMenu))
	if got := goString(send(send(tr.lazyMenu, "itemAtIndex:", 0), "title")); got != "Connected" {
		t.Fatalf("hydrated root title = %q, want %q", got, "Connected")
	}
	subMenu := send(send(tr.lazyMenu, "itemAtIndex:", 1), "submenu")
	send(delegate, "menuNeedsUpdate:", uintptr(subMenu))
	if got := goString(send(send(subMenu, "itemAtIndex:", 0), "title")); got != "Node A\t18 ms" {
		t.Fatalf("hydrated submenu title = %q, want %q", got, "Node A\t18 ms")
	}

	// Updating while open refreshes the live NSMenuItem in place.
	b.UpdateMenuItem(&platform.MenuItem{ID: 2001, Label: "Live", Visible: true, Enabled: true})
	if got := goString(send(send(tr.lazyMenu, "itemAtIndex:", 0), "title")); got != "Live" {
		t.Fatalf("open live update title = %q, want %q", got, "Live")
	}

	// Close, update again (deferred without touching live item), then reopen.
	send(delegate, "menuDidClose:", uintptr(tr.lazyMenu))
	b.UpdateMenuItem(&platform.MenuItem{ID: 2001, Label: "Deferred", Visible: true, Enabled: true})
	if got := goString(send(send(tr.lazyMenu, "itemAtIndex:", 0), "title")); got != "Live" {
		t.Fatalf("closed UpdateMenuItem mutated native item eagerly: %q", got)
	}
	send(delegate, "menuNeedsUpdate:", uintptr(tr.lazyMenu))
	if got := goString(send(send(tr.lazyMenu, "itemAtIndex:", 0), "title")); got != "Deferred" {
		t.Fatalf("reopened title after closed update = %q, want %q", got, "Deferred")
	}
}

// TestTrayNoOpSetters checks that unchanged SetTitle, SetTitleMonospaced,
// SetToolTip, and SetImage calls short-circuit while real changes still apply.
func TestTrayNoOpSetters(t *testing.T) {
	_, tr := setupTrayTest(t)

	red := testPNG(t, color.NRGBA{R: 255, A: 255})
	blue := testPNG(t, color.NRGBA{B: 255, A: 255})
	if err := tr.SetImage(red, true); err != nil {
		t.Fatal(err)
	}
	img1 := send(tr.button, "image")
	if img1 == 0 {
		t.Fatal("button image not set")
	}
	// Identical PNG + template must not replace the NSImage instance.
	if err := tr.SetImage(bytes.Clone(red), true); err != nil {
		t.Fatal(err)
	}
	if img2 := send(tr.button, "image"); img2 != img1 {
		t.Fatal("identical SetImage replaced NSImage")
	}
	// Flipping template or changing bytes must replace the NSImage.
	if err := tr.SetImage(red, false); err != nil {
		t.Fatal(err)
	}
	img3 := send(tr.button, "image")
	if img3 == img1 {
		t.Fatal("template change did not replace NSImage")
	}
	// Mutating caller slice must not affect stored snapshot.
	copyRed := bytes.Clone(red)
	if err := tr.SetImage(copyRed, true); err != nil {
		t.Fatal(err)
	}
	img4 := send(tr.button, "image")
	copy(copyRed, blue)
	if err := tr.SetImage(blue, true); err != nil {
		t.Fatal(err)
	}
	if send(tr.button, "image") == img4 {
		t.Fatal("distinct image skipped due to aliased slice")
	}

	tr.SetTitle("12\u2007KB/s")
	if got := goString(send(tr.button, "title")); got != "12\u2007KB/s" {
		t.Fatalf("title = %q", got)
	}
	// Switching to monospaced font clears titleSet so figure-space normalization applies.
	tr.SetTitleMonospaced(true)
	tr.SetTitle("12\u2007KB/s")
	if got := goString(send(tr.button, "title")); got != "12 KB/s" {
		t.Fatalf("monospaced title = %q, want %q", got, "12 KB/s")
	}
	tr.SetToolTip("Lanflow")
	if got := goString(send(tr.button, "toolTip")); got != "Lanflow" {
		t.Fatalf("toolTip = %q", got)
	}
}

func BenchmarkTraySetMenuClosed(b *testing.B) {
	_, tr := setupTrayTest(b)

	subItems := make([]*platform.MenuItem, 40)
	for i := range subItems {
		subItems[i] = &platform.MenuItem{
			ID: 5000 + i, Label: "Node", Badge: "24 ms", KeepOpen: true,
			Visible: true, Enabled: true, Type: platform.MenuItemRadio,
		}
	}
	menu := &platform.Menu{Items: []*platform.MenuItem{
		{ID: 4998, Label: "Speed: 1.2 MB/s", Visible: true, Enabled: true, KeepOpen: true},
		{ID: 4999, Label: "Group", Visible: true, Enabled: true, Submenu: &platform.Menu{Items: subItems}},
	}}

	b.ResetTimer()
	for range b.N {
		tr.SetMenu(menu)
	}
}

func BenchmarkTrayBuildMenuEager(b *testing.B) {
	bk, tr := setupTrayTest(b)

	subItems := make([]*platform.MenuItem, 40)
	for i := range subItems {
		subItems[i] = &platform.MenuItem{
			ID: 6000 + i, Label: "Node", Badge: "24 ms", KeepOpen: true,
			Visible: true, Enabled: true, Type: platform.MenuItemRadio,
		}
	}
	menu := &platform.Menu{Items: []*platform.MenuItem{
		{ID: 5998, Label: "Speed: 1.2 MB/s", Visible: true, Enabled: true, KeepOpen: true},
		{ID: 5999, Label: "Group", Visible: true, Enabled: true, Submenu: &platform.Menu{Items: subItems}},
	}}

	b.ResetTimer()
	for range b.N {
		withPool(func() {
			dropOwner(tr.owner)
			_ = bk.buildMenu(menu, "", tr.owner)
		})
	}
}
