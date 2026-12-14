"""Finder layout for dmgbuild. The input folder contains the verified bundle."""

import os

stage = defines["stage"]
format = "UDZO"
files = [os.path.join(stage, "Blackbird.app")]
symlinks = {"Applications": "/Applications"}
icon = os.path.join(stage, "Blackbird.app", "Contents", "Resources", "Blackbird.icns")
background = os.path.join(stage, "install.png")
window_rect = ((180, 140), (640, 404))
icon_size = 112
text_size = 14
icon_locations = {"Blackbird.app": (157, 199), "Applications": (483, 199)}
