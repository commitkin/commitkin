use unicode_width::UnicodeWidthStr;

// The old badge printer reserves four columns for the label.
pub fn fits(label: &str) -> bool {
    label.width() <= 4
}
