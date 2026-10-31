from canbus_mock.gui.mode_view import ModeView


class ReplayView(ModeView):
    supports_pause = True

    def build_schedule(self):
        self.status.emit("warn", "replay view not implemented yet")
        return None
