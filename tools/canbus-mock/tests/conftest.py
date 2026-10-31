from pathlib import Path

import pytest

from canbus_mock.core.dbc import Dbc

FIXTURES = Path(__file__).parent / "fixtures"


@pytest.fixture
def test_dbc() -> Dbc:
    return Dbc.load(FIXTURES / "test.dbc")


@pytest.fixture
def motor(test_dbc):
    return test_dbc.frame("Motor")
