use badge::fits;

#[test]
fn badge_labels() {
    let json = format!(
        r#"{{"plain":{},"joined_emoji":{}}}"#,
        fits("DEV"),
        fits("👩‍💻A"),
    );
    std::fs::write("/tmp/observations.json", json).unwrap();
}
