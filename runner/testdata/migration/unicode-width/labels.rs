use badge::fits;

#[test]
fn short_labels_fit() {
    assert!(fits("DEV"));
    assert!(!fits("GUEST"));
}
