# UI spike: GPUI Kit 0.11.0 (task 1.4)

Gallery: `crates/app/examples/gallery.rs`. It is throwaway code, but every snippet below compiles inside it.

```bash
export PATH=$HOME/.cargo/bin:$PATH
cargo run  -p leaks-manager --example gallery                 # interactive gallery
GALLERY_SCENE=dialog cargo run -p leaks-manager --example gallery
cargo test -p leaks-manager --example gallery                 # 15 headless window tests
```

`GALLERY_SCENE` picks a start-up state, so a screenshot can show something that would otherwise need a pointer. Values: `dialog`, `alert`, `toast`, `collapsed`, `prompt`, `dark`, `light`, `close` (removes the window after 2 s).

Environment: Linux (CachyOS), KDE Plasma on Wayland, Mesa RADV. The kit enables both the `wayland` and `x11` backends. With `DISPLAY` unset the gallery still opened and rendered, so the native Wayland backend works. I did not confirm which backend GPUI picks when both `DISPLAY` and `WAYLAND_DISPLAY` are set. Versions: `gpui-kit =0.11.0`, `gpui-component 0.11.0`, `gpui-base 0.11.0`, GPUI snapshot `gpui-pre =0.3.14`.

## Sources read

- `gpui-kit-0.11.0`: `README.md`, `TESTING.md`, `src/lib.rs`, `src/test.rs`, `tests/common`, and `tests/integration/{overlays,controls,menu,search,test_macro}.rs`. The integration tests are the closest thing to compiled examples; the crate ships no `examples/`.
- `gpui-component-0.11.0`: `lib.rs`, `root.rs`, `window_ext.rs`, `theme/mod.rs`, `sidebar/*`, `table/*`, `pagination.rs`, `dialog/*`, `tab/*`, `input/number_input.rs`, `checkbox.rs`, `combobox.rs`, `select.rs`, `searchable_list/*`, `hover_card.rs`, `menu/*`, `notification.rs`, `progress/*`, `scroll/*`, `badge.rs`, `tag.rs`, `attachment.rs`.
- `gpui-base-0.11.0`: `number_input.rs`, `input/base/state.rs` (`InputState` builders), `test_support.rs`.
- `gpui-pre-0.3.14`: `app.rs` (`prompt_for_paths`, `reveal_path`, `on_window_closed`, `set_prompt_builder`), `window.rs` (`prompt`, `observe_window_appearance`, `dispatch_event`), `interactive.rs` (`ExternalPaths`, `FileDropEvent`), `elements/img.rs`, `elements/div.rs` (`on_drop`, `drag_over`).
- `gpui-pre-linux-0.3.14`: `platform.rs` (file chooser via the XDG portal, reveal via the portal or `xdg-open`), and `x11/window.rs` / `wayland/window.rs` `prompt` (returns `None`).
- `gpui-kit-assets-0.11.0`: `README.md`, `default-icons.txt`.

## How each row was checked

- **screenshot**: the gallery ran on this machine, I captured the window with `spectacle`, and I looked at the PNG.
- **headless**: a `#[gpui_kit::test]` in `gallery.rs` drives the real component (click, hover, typing, dispatched events) and asserts state. All 15 tests pass, including with `DISPLAY` and `WAYLAND_DISPLAY` unset.
- **manual**: implemented and logged to stdout, but it needs a human (drag from a file manager, clicking a native dialog).

## Results

Paths are relative to `gpui_kit::component` unless they start with `gpui_kit::`. Types re-exported from GPUI are `gpui_kit::X`.

| Row | Component / API chosen | Status | Notes and gotchas |
| --- | --- | --- | --- |
| Collapsible sidebar with groups | `sidebar::{Sidebar, SidebarGroup, SidebarMenu, SidebarMenuItem, SidebarToggleButton, SidebarCollapsible}` | verified (screenshot, headless) | Use `.collapsible(SidebarCollapsible::Offcanvas)`: the sidebar goes to width 0 and the content fills the window, which is what the spec asks for. `Icon` (the `true` default) leaves an icon rail. `collapsed` is app state you pass in; the toggle button only calls your `on_click`. `Sidebar<E>` children must all be one type, here `SidebarGroup<SidebarMenu>`. Test ids: the toggle is `"collapse"`; menu items are `"<group>-<menu>-<item>"` inside `"sidebar"`, so Albums is `within("sidebar").click("0-0-1")`. |
| Table with external paging | `table::{DataTable, TableState, TableDelegate, Column}` + `pagination::Pagination` | verified (screenshot, headless) | The delegate holds only the current page's rows. On a page click, replace `*table.delegate_mut()` and call `table.refresh(cx)`. `Pagination` is stateless: pass `current_page` and `total_pages` and handle `on_click(&usize)`. Page buttons have id `usize` inside `"pages"`. `DataTable` scrolls virtually inside a fixed-height parent; give it a height. `TableDelegate::context_menu` gives a right-click row menu for free. |
| Modal dialog with tabs and footer actions | `WindowExt::open_dialog` → `dialog::Dialog` (`.title`, `.child`, `.footer`, `.w`), `dialog::DialogFooter`, `tab::{TabBar, Tab}` | verified (screenshot, headless) | The builder closure **re-runs** whenever the dialog layer rebuilds. Create the form state (inputs, tab index, busy flag) as entities **before** `open_dialog` and capture them. A plain `Dialog` renders no buttons from `button_props`; you build the footer yourself. I made the footer its own view that `cx.observe`s the form. The kit docs say the builder is not re-run on every frame (view caching), so a footer built inline in the builder may show a stale `busy` state; I did not test that variant. Close with `window.close_dialog(cx)`. Tested headless: the submit runs on the background executor; while busy, Save/Cancel, the checkbox and the second tab report disabled and typing into the name input changes nothing; failure keeps the dialog open with the input intact plus an error toast; success closes it plus a toast; tab click switches the body; checkbox click toggles. |
| Form controls, numeric input | `input::{Input, InputState, NumberInput}`, `checkbox::Checkbox`, `button::Button`, `label::Label` | verified (screenshot, headless) | `NumberInput` steps on its own only if the state has a step: `InputState::new(window, cx).step(1.0).min(0.0)` (tested: two Up presses take 3 to 5; the +/− buttons were not clicked). Without `.step(..)` it only emits `NumberInputEvent::Step` and the app must change the value (from source, not exercised). `Input` reports no `disabled` state to test snapshots (`None`); `Checkbox`, `Button` and `Tab` do. `.disabled(bool)` exists on `Input`, `NumberInput`, `Checkbox`, `Button` (via `Disableable`) and on `Tab`. `Checkbox` is controlled: pass `.checked(state)` and update it in `on_click(&bool)`. |
| Searchable multi-select, removable chips | `combobox::{Combobox, ComboboxState}` with `.multiple(true).searchable(true)`, `searchable_list::SearchableVec`, chips are `tag::Tag` + `Button` in `Combobox::render_trigger` | verified (screenshot; headless: search "Fo" + Enter adds Fox, then removing chips leaves the right ones) | **Chips are partly hand-built.** The default multi trigger is comma-joined text. `render_trigger(\|ctx, window, cx\| ..)` gives `ctx.selection()`; draw each item as a `Tag` with a close `Button` (after `cx.stop_propagation()`; the kit's `dismiss` deliberately lets trigger presses through for this). **Remove by value**, not with `remove_selected_index`: that matches the stored `IndexPath`, which is a position in the *filtered* view at selection time, so two selections can share one. The gallery filters `selected_values()` and calls `set_selected_values(&rest, window, cx)`, and keys chip ids by position in the selection. Neither `set_selected_values` nor `remove_selected_index` emits `ComboboxEvent`; the app must update its own state after a chip removal. `Vec<T>` as a delegate does **not** filter; use `SearchableVec::new(items)`. Events from the popup: `ComboboxEvent::Change(values)` and `Confirm(values)`. |
| Searchable single-select accepting free text | `combobox::{Combobox, ComboboxState}` with a custom `searchable_list::SearchableListDelegate` | verified (headless: typing "Brand New" + Enter selects it) | **Free text is not built in.** In the gallery, `FreeTextAlbums::perform_search` inserts a synthetic item at the top whenever the query has no exact match. Its `title()` and `value()` are the typed text, so the closed trigger shows the plain value (asserted). Only its row `render()` says "Create “…”". Only what the delegate implements is needed: `items_count`, `item`, `position`, `perform_search`. `select::Select` has the same delegate model; I used Combobox for both rows so the code stays the same. |
| Hover popover | `hover_card::HoverCard` (`.trigger(..)`, `.content(\|state, window, cx\| ..)`, `.open_delay`, `.close_delay`) | verified (headless) | Default open delay is 600 ms. Not screenshotted, because it needs a pointer hover. |
| Row and card action menus | `menu::{DropdownMenu, PopupMenu, PopupMenuItem}`: `Button::new(..).dropdown_menu(\|menu, window, cx\| menu.item(PopupMenuItem::new("Edit").on_click(..)))` | verified (headless: row and card menus open, item runs, menu closes; right-click on a row opens the `context_menu`); trigger buttons in screenshot | `DropdownMenu` is implemented for `Button`, `InputGroupButton`, `SidebarHeader` and `SidebarFooter` (grep of the crate). Right-click row menu: `TableDelegate::context_menu`; rows have id `("row", n)`. `PopupMenuItem::on_click` takes a closure, so no `Action` type is needed. `menu.menu(label, Box<dyn Action>)` is the action-based form. The open menu has test id `"popup-menu"` and its items are `0usize, 1usize, ..`. |
| Toast notifications | `WindowExt::push_notification(Notification::success/error/info/warning(msg), cx)` | verified (screenshot, headless) | Appears top-right and stacks. `.autohide(false)` keeps it until closed. The window layers that render dialogs, sheets and toasts are mounted automatically by `gpui_kit::open_window`; no manual `Root::render_*` calls are needed. |
| External file drop target | `div().id(..).on_drop(cx.listener(\|this, paths: &ExternalPaths, window, cx\| ..)).drag_over::<ExternalPaths>(\|style, _, _, _\| ..)` | **hand-built**; verified headless (simulated drop), real drag **needs manual check** | No drop-zone component exists (`attachment.rs` is a file chip, not a drop zone). `ExternalPaths::paths()` returns `&[PathBuf]`, which is exactly what decision 7 needs. The test dispatches `PlatformInput::FileDrop(FileDropEvent::{Entered, Pending, Submit})`. |
| Progress | `progress::Progress::new(id).value(0..=100.)` | verified (screenshot) | `value` is a percentage. `.loading(true)` gives the indeterminate bar. |
| Scroll area | `scroll::ScrollableElement` trait: `div().id(..).overflow_y_scrollbar()` | verified (screenshot) | Import the trait (`use gpui_kit::component::scroll::ScrollableElement as _;`). The element needs an id and a bounded height. |
| Badge | `badge::Badge::new().count(n).child(..)` (counter dot), `tag::Tag::primary().child("Unsynced")` (label pill) | verified (screenshot) | shadcn's "badge" maps to `Tag`; the kit's `Badge` is a notification counter overlay. |
| External file drop gives filesystem paths | same as the drop target row | verified headless; **needs manual check** | Manual: run the gallery, drag 1–3 files from Dolphin onto "Drop files here". The box turns accent-coloured while hovering, then lists the paths, and stdout prints `[gallery] dropped path: /abs/path`. |
| Native open-file prompt filtered to images | `cx.prompt_for_paths(PathPromptOptions { files, directories, multiple, prompt })` | **filter missing**; prompt **needs manual check** | `PathPromptOptions` has **no file-type filter** in this GPUI snapshot. The gallery checks the extension after selection (`IMAGE_EXTENSIONS`) and shows a warning toast for non-images. On Linux this is the XDG portal file chooser (`ashpd`). Manual: click "Pick image…", choose a PNG; the image beside the drop box changes and stdout prints `open-file prompt picked image: …`. Choose a `.txt`: a "Not an image file" toast appears. Cancel prints `open-file prompt cancelled`. |
| Native confirm prompt (yes/no) | `window.prompt(PromptLevel::Info, msg, Some(detail), &["Yes", "No"], cx)` → `oneshot::Receiver<usize>` | renders (screenshot); answer **needs manual check**; native only on macOS | On Linux (X11 and Wayland) `PlatformWindow::prompt` returns `None`, so GPUI draws its own **fallback in-window prompt**: unstyled, light even in dark mode, and it clipped the detail text in the screenshot. On macOS it should be a real `NSAlert` (not checked; needs a Mac). Options for Linux: use the kit's `WindowExt::open_alert_dialog` (compiled and screenshotted in the gallery as `confirm_delete`, `GALLERY_SCENE=alert`; its buttons were not clicked), or install a custom renderer with `cx.set_prompt_builder(..)` (not tried). Manual: `GALLERY_SCENE=prompt`, click Yes or No; stdout prints `confirm prompt answered: Yes`/`No`. |
| Image loaded from a filesystem path | `img(path_buf)` (`ImageSource: From<PathBuf>`), `.object_fit(ObjectFit::Cover)`, `.with_fallback(\|\| ..)` | verified (screenshot: `svelte/static/images/default-album.png`) | Missing or broken files show the `with_fallback` element, which is the hook for the compiled-in default album image (decision 8). `img` caches by path (I did not test the cache). After overwriting a file at the same path, call `ImageSource::from(path).remove_asset(cx)` or change the path. |
| Reveal in file manager | `cx.reveal_path(&path)` | **needs manual check** | On Linux it goes through the portal `OpenDirectory` and falls back to `xdg-open` on the parent directory. Manual: click "Reveal image in file manager"; Dolphin opens with `default-album.png` selected (portal) or its folder open (fallback); stdout prints `reveal_path …`. |
| System light/dark appearance | `Theme::sync_system_appearance(Some(window), cx)` + `cx.observe_window_appearance(window, ..)` | verified (screenshot: follows this desktop's dark scheme; `light` and `dark` scenes forced); live switching **needs manual check** | **Not automatic:** `theme::init` forces Light. Also, on Wayland `window.appearance()` reports `Light` while `open_window`'s build closure runs and only becomes `Dark` a moment later, so a one-off sync at start-up is wrong. The observer is required. Manual: run the gallery, change the KDE colour scheme between Breeze Light and Breeze Dark; the window re-themes and stdout prints `appearance changed: …`. |
| Headless window test | `#[gpui_kit::test]`, `gpui_kit::test::{TestWindowExt, TestAppContextExt}` | verified: 15 tests pass, also with no display server | Needs `gpui-kit = { version = "=0.11.0", features = ["test-support"] }` in `[dev-dependencies]`, which I added. This pulls `proptest` and related crates into `Cargo.lock` (+429 lines). Plain `cargo test -p leaks-manager` does **not** run tests in examples; use `--example gallery`. Tests in `src/` run normally. |
| (extra) Closing the last window quits on Linux | default behaviour | verified (`GALLERY_SCENE=close`: the process exited 2 s after `remove_window`) | Nothing to add for Linux. For macOS keep-running/reopen, look at `Application::with_quit_mode(QuitMode::..)` and `Application::on_reopen` (seen in source, untested). |

## Gaps the app has to fill

1. **Chips in multi-select**: `render_trigger`, plus `Tag` and a close `Button` that removes by value (about 35 lines, in the gallery).
2. **Free text in single-select**: a custom `SearchableListDelegate` with a synthetic first item (about 60 lines, in the gallery).
3. **Drop zone**: a styled `div` with `on_drop` and `drag_over::<ExternalPaths>`; no component exists.
4. **Image filter on the open-file prompt**: not supported; check the extension after selection.
5. **Native yes/no prompt on Linux**: GPUI falls back to a crude in-window prompt. Prefer the kit's `open_alert_dialog` (the gallery's `confirm_delete`), or a `set_prompt_builder` renderer. macOS should be native.
6. **Appearance following**: must be wired up (observer); see the cheat sheet.
7. **Icons need `.with_assets(gpui_kit::assets::Assets)`** on the `Application`. `crates/app/src/main.rs` does not call it yet, so icons there (sidebar toggle, menu ellipsis, chip ×) would render blank. The fix is one line in `main.rs`, which this spike was not allowed to edit.

## API cheat sheet

All snippets come from `examples/gallery.rs`, which compiles against gpui-kit 0.11.0. Some are trimmed (logging removed, `...` for elided code); the full versions are in the file.

Imports used by the gallery:

```rust
use gpui_kit::component::{
    ActiveTheme as _, Disableable as _, IconName, IndexPath, Sizable as _, Theme, ThemeMode,
    WindowExt as _,
    badge::Badge,
    button::{Button, ButtonVariant, ButtonVariants as _},
    checkbox::Checkbox,
    combobox::{Combobox, ComboboxEvent, ComboboxState},
    dialog::DialogFooter,
    h_flex, v_flex,
    hover_card::HoverCard,
    input::{Input, InputState, NumberInput},
    menu::{DropdownMenu as _, PopupMenu, PopupMenuItem},
    notification::Notification,
    pagination::Pagination,
    progress::Progress,
    scroll::ScrollableElement as _,
    searchable_list::{SearchableListDelegate, SearchableListItem, SearchableVec},
    sidebar::{Sidebar, SidebarCollapsible, SidebarGroup, SidebarMenu, SidebarMenuItem, SidebarToggleButton},
    tab::{Tab, TabBar},
    table::{Column, DataTable, TableDelegate, TableState},
    tag::Tag,
};
use gpui_kit::prelude::FluentBuilder as _; // .when(..); not in the gpui_kit::* glob
use gpui_kit::*;                            // GPUI: div, px, Entity, Context, Window, ...
```

### Open a window (root and theme setup)

`gpui_kit::open_window` wraps your view in the Base `Root`; dialog, sheet and toast layers come with it. Call `gpui_kit::init` first.

```rust
fn main() {
    gpui_kit::application()
        .with_assets(gpui_kit::assets::Assets) // otherwise icons are blank
        .run(|cx| {
            gpui_kit::init(cx);
            let options = WindowOptions {
                titlebar: Some(TitlebarOptions {
                    title: Some("Leaks Manager Gallery".into()),
                    ..Default::default()
                }),
                window_bounds: Some(WindowBounds::Windowed(Bounds::centered(
                    None,
                    size(px(1200.), px(900.)),
                    cx,
                ))),
                ..Default::default()
            };
            gpui_kit::open_window(options, cx, |window, cx| {
                Theme::sync_system_appearance(Some(window), cx);
                cx.new(|cx| Gallery::new(window, cx))
            })
            .expect("failed to open window");
        });
}
```

### Create entities, subscribe, observe appearance

```rust
impl Gallery {
    fn new(window: &mut Window, cx: &mut Context<Self>) -> Self {
        let table = cx.new(|cx| TableState::new(SongsPage::load(1), window, cx));
        let count = cx.new(|cx| InputState::new(window, cx).step(1.0).min(0.0).default_value("3"));
        let artists = cx.new(|cx| {
            ComboboxState::new(SearchableVec::new(names), vec![IndexPath::default().row(0)], window, cx)
                .multiple(true)
                .searchable(true)
        });
        let subscriptions = vec![
            cx.subscribe(&artists, |_, _, ev: &ComboboxEvent<_>, _| match ev {
                ComboboxEvent::Change(v) => log(format!("multi-select change: {v:?}")),
                ComboboxEvent::Confirm(v) => log(format!("multi-select confirm: {v:?}")),
            }),
            // Follow the system appearance (theme::init forces Light).
            cx.observe_window_appearance(window, |_, window, cx| {
                Theme::sync_system_appearance(Some(window), cx);
            }),
        ];
        // keep `subscriptions` in a field; dropping a Subscription unsubscribes
        ...
    }
}
```

Read state with `entity.read(cx)` and change it with `entity.update(cx, |state, cx| { ..; cx.notify(); })`. In render, `cx.listener(|this, event, window, cx| ..)` turns a method into a `Fn(&E, &mut Window, &mut App)` callback.

### Open a dialog

```rust
fn open_edit_dialog(window: &mut Window, cx: &mut App) {
    // Persistent state is created before open_dialog: the builder re-runs.
    let form = cx.new(|cx| EditForm::new(window, cx));
    let footer = cx.new(|cx| EditFooter::new(form.clone(), cx)); // observes `form`
    window.open_dialog(cx, move |dialog, _, _| {
        dialog
            .title("Edit song")
            .w(px(460.))
            .child(form.clone())
            .footer(footer.clone())
    });
}

// EditFooter::render
DialogFooter::new()
    .child(Button::new("cancel").label("Cancel").disabled(busy)
        .on_click(|_, window, cx| window.close_dialog(cx)))
    .child(Button::new("save").primary().label("Save").loading(busy).disabled(busy)
        .on_click(move |_, window, cx| form.update(cx, |form, cx| form.submit(window, cx))))
```

### Push a toast

```rust
window.push_notification(Notification::success(format!("Saved {name}")), cx);
window.push_notification(Notification::error("Could not write tags to 2 songs").autohide(false), cx);
```

### Background work, then update an entity (the action helper pattern)

```rust
fn submit(&mut self, window: &mut Window, cx: &mut Context<Self>) {
    self.busy = true;
    cx.notify();
    let name = self.name.read(cx).value().to_string();
    cx.spawn_in(window, async move |this, cx| {
        let result: Result<String, String> = cx
            .background_executor()
            .spawn(async move {
                // blocking core call goes here (runs off the main thread)
                Ok(name)
            })
            .await;
        this.update_in(cx, |this, window, cx| {
            this.busy = false;
            cx.notify();
            match result {
                Ok(name) => {
                    window.close_dialog(cx);
                    window.push_notification(Notification::success(format!("Saved {name}")), cx);
                }
                Err(err) => window.push_notification(
                    Notification::error(format!("Could not save song: {err}")), cx),
            }
        })
        .ok();
    })
    .detach();
}
```

Use `cx.spawn(async move |weak, cx| ..)` (with `AsyncApp`) when no window is needed. Timers: `cx.background_executor().timer(Duration::from_secs(2)).await`.

### External file drop

```rust
div()
    .id("drop-target")
    .drag_over::<ExternalPaths>(move |style, _, _, _| style.bg(accent))
    .on_drop(cx.listener(|this, paths: &ExternalPaths, _, cx| {
        this.dropped = paths.paths().to_vec(); // Vec<PathBuf>
        cx.notify();
    }))
```

### Open-file prompt (no type filter available)

```rust
let rx = cx.prompt_for_paths(PathPromptOptions {
    files: true,
    directories: false,
    multiple: false,
    prompt: Some("Use as artwork".into()),
});
cx.spawn_in(window, async move |this, cx| {
    let picked = match rx.await {
        Ok(Ok(Some(paths))) => paths.into_iter().next(),
        Ok(Ok(None)) => None,          // cancelled
        Ok(Err(err)) => { log(format!("{err:#}")); None } // portal failure
        Err(_) => None,
    };
    let Some(path) = picked else { return };
    this.update_in(cx, |this, window, cx| {
        if is_image(&path) { this.image_path = path; cx.notify(); }
        else { window.push_notification(Notification::warning("Not an image file"), cx); }
    })
    .ok();
})
.detach();
```

### Yes/no: kit alert dialog (looks right on every platform)

```rust
window.open_alert_dialog(cx, |alert, _, _| {
    alert
        .title("Delete album?")
        .description("The album is removed from its songs and from Apple Music.")
        .ok_text("Delete")
        .ok_variant(ButtonVariant::Danger)
        .show_cancel(true)
        .on_ok(|_, _, _| true)      // return false to keep it open
        .on_cancel(|_, _, _| true)
});
```

### Yes/no: platform prompt (native on macOS, GPUI fallback on Linux)

```rust
let answer = window.prompt(PromptLevel::Info, "Open Apple Music?",
    Some("Apple Music is not running. Open it and sync?"), &["Yes", "No"], cx);
cx.spawn(async move |_, _| match answer.await {
    Ok(0) => log("Yes"),
    Ok(_) => log("No"),
    Err(_) => log("prompt dropped"),
})
.detach();
```

### Image from a path, and reveal

```rust
img(image_path.clone())          // PathBuf → ImageSource
    .size(px(110.))
    .object_fit(ObjectFit::Cover)
    .with_fallback(|| div().child("image failed").into_any_element())

cx.reveal_path(&path);           // file manager
cx.open_with_system(&path);      // default app (not tried)
```

### Sidebar, table paging, menus, selects (short forms)

```rust
Sidebar::new("sidebar")
    .collapsible(SidebarCollapsible::Offcanvas)
    .collapsed(self.collapsed)
    .child(SidebarGroup::new("Library").child(SidebarMenu::new().children(items)))
// items: SidebarMenuItem::new("Albums").active(self.section == 1).on_click(move |_, _, cx| ..)
SidebarToggleButton::new().collapsed(self.collapsed)
    .on_click(cx.listener(|this, _, _, cx| { this.collapsed = !this.collapsed; cx.notify(); }))

DataTable::new(&self.table).stripe(true).bordered(true)
Pagination::new("pages").current_page(self.page).total_pages(total_pages)
    .on_click(cx.listener(|this, page: &usize, _, cx| this.set_page(*page, cx)))
// set_page: self.table.update(cx, |t, cx| { *t.delegate_mut() = SongsPage::load(page); t.refresh(cx); });

Button::new("card-menu").icon(IconName::EllipsisVertical).ghost().xsmall()
    .dropdown_menu(|menu: PopupMenu, _, _| {
        menu.item(PopupMenuItem::new("Edit").on_click(|_, _, _| ..))
            .separator()
            .item(PopupMenuItem::new("Delete").on_click(|_, _, _| ..))
    })

Combobox::new(&self.artists).placeholder("Artists").render_trigger(move |ctx, _, cx| {
    h_flex().gap_1().children(ctx.selection().iter().enumerate().map(|(pos, (_, item))| {
        let (artists, value) = (artists.clone(), item.clone());
        Tag::secondary().child(h_flex().gap_1().child(item.clone()).child(
            Button::new(("chip-x", pos)).icon(IconName::Close).ghost().xsmall()
                .on_click(move |_, window, cx| {
                    cx.stop_propagation();
                    artists.update(cx, |s, cx| {
                        let rest: Vec<SharedString> =
                            s.selected_values().into_iter().filter(|v| v != &value).collect();
                        s.set_selected_values(&rest, window, cx); // emits no ComboboxEvent
                    });
                })))
    }))
})

HoverCard::new("producer-hover")
    .trigger(Button::new("hover-trigger").label("Hover me"))
    .content(|_, _, _| v_flex().child("Producer: Demo"))
```

### Headless window test

`crates/app/Cargo.toml`:

```toml
[dev-dependencies]
gpui-kit = { version = "=0.11.0", features = ["test-support"] }
```

Inside the test module, **import explicitly; do not `use gpui_kit::*`**. With `test-support` the glob brings in GPUI's `test` attribute and shadows Rust's `#[test]`.

```rust
#[cfg(test)]
mod tests {
    use gpui_kit::component::WindowExt as _;
    use gpui_kit::test::{TestAppContextExt as _, TestWindowExt as _};
    use gpui_kit::{AppContext as _, Bounds, Entity, TestAppContext, WindowBounds,
        WindowHandle, WindowOptions, base::Root, point, px, size};
    use std::time::Duration;

    fn open(cx: &mut TestAppContext) -> (WindowHandle<Root>, Entity<Gallery>) {
        cx.update(|cx| {
            gpui_kit::init(cx);
            cx.set_reduce_motion(true);
            let (window, view) = gpui_kit::open_window(
                WindowOptions {
                    window_bounds: Some(WindowBounds::Windowed(Bounds {
                        origin: point(px(0.), px(0.)),
                        size: size(px(1200.), px(1400.)),
                    })),
                    ..Default::default()
                },
                cx,
                |window, cx| cx.new(|cx| Gallery::new(window, cx)),
            )
            .expect("open test window");
            (window.downcast::<Root>().expect("Base Root"), view)
        })
    }

    #[gpui_kit::test]
    async fn dialog_submit_runs_in_background_then_closes(cx: &mut TestAppContext) {
        let (handle, _) = open(cx);
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            window.click("open-dialog", cx);
        })
        .unwrap();
        cx.wait_for(handle.into(), Duration::from_secs(2), |window, _| {
            window.try_find("dialog").is_some()
        })
        .await;
        cx.update_window(handle.into(), |_, window, cx| {
            window.within("dialog").click("save", cx);
        })
        .unwrap();
        cx.run_until_parked();
        cx.wait_for(handle.into(), Duration::from_secs(5), |window, cx| {
            !window.has_active_dialog(cx) && window.try_find("notification").is_some()
        })
        .await;
    }
}
```

Test-id rules that came up:
- Kit components register their own id: `Button::new("save")`, `Input::new(&s).id("name")`, `"dialog"`, `"notification"`, `"popup-menu"`, and so on.
- Your own `div`s need `.id(..).test_support()`; `TestSupportExt` is in the `gpui_kit::*` glob.
- Scope with `window.within("dialog")`.
- Typing goes through `window.input("text", cx)` and keys through `window.press("enter" | "secondary-a", cx)`.
- Pointer events (clicks, drops) use real hit testing, so the target must be inside the window's viewport. A drop on an element scrolled out of view silently does nothing; the gallery's test window is 1400 px tall for this reason.
- Simulate a file drop with `window.dispatch_event(PlatformInput::FileDrop(FileDropEvent::Entered { position, paths }), cx)`, followed by `Pending` and `Submit`.
