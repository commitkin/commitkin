from app import transcript


def test_export_completes():
    assert transcript()[-1] == "Ready"
