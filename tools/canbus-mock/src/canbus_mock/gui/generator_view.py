from canbus_mock.gui.mode_view import ModeView


class GeneratorView(ModeView):

    def build_schedule(self):
        self.status.emit("warn", "generator view not implemented yet")
        return None
