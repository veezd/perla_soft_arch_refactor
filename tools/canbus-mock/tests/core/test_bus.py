from canbus_mock.core.bus import Interface, list_interfaces


def make_iface(root, name, type_, flags):
    d = root / name
    d.mkdir()
    (d / "type").write_text(f"{type_}\n")
    (d / "flags").write_text(f"{flags}\n")


def test_list_interfaces_reads_fake_sysfs(tmp_path):
    make_iface(tmp_path, "vcan0", 280, "0x1")
    make_iface(tmp_path, "can1", 280, "0x0")
    make_iface(tmp_path, "eth0", 1, "0x1003")
    assert list_interfaces(tmp_path) == [Interface("can1", False), Interface("vcan0", True)]


def test_list_interfaces_missing_dir(tmp_path):
    assert list_interfaces(tmp_path / "nope") == []
