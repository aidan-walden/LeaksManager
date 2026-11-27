#[allow(dead_code)]
mod artist_mapping;
#[allow(dead_code)]
mod import_flow;
#[allow(dead_code)]
mod paging;
#[allow(dead_code)]
mod sync_state;

use gpui_kit::*;

struct MainWindow;

impl Render for MainWindow {
    fn render(&mut self, _: &mut Window, _: &mut Context<Self>) -> impl IntoElement {
        div().size_full()
    }
}

fn main() {
    gpui_kit::application().run(|cx| {
        gpui_kit::init(cx);
        let options = WindowOptions {
            titlebar: Some(TitlebarOptions {
                title: Some("Leaks Manager".into()),
                ..Default::default()
            }),
            ..Default::default()
        };
        gpui_kit::open_window(options, cx, |_, cx| cx.new(|_| MainWindow))
            .expect("failed to open window");
    });
}
