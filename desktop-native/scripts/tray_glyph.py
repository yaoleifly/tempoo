#!/usr/bin/env python3
"""Draws the menu bar portraits from the app icon's line art.

A template image is alpha only, so one drawing can't serve both bars: on a
dark one its ink turns white, and a face drawn as a hole turns black. So
there are two, both 36 pixels tall, which is what mygo shows at 18 points
on a Retina display (32 pixels came out blurred):

    almaTrayTemplate@2x.png      light bar: dark hair and eyes, clear face
    almaTrayTemplateDark@2x.png  dark bar: lit hair and face, clear lines

    python3 desktop-native/scripts/tray_glyph.py [out-dir]   (numpy, scipy, Pillow)
"""
import os
import sys

import numpy as np
from PIL import Image
from scipy import ndimage as nd

K = 4  # the art is worked on at four times its 512 pixels
HEIGHT, MARGIN = 36, 1
CROP = (97, 76, 424, 388)  # the head, without the collar and shoulders
ROOT = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..")
OUT = sys.argv[1] if len(sys.argv) > 1 else os.path.join(
    ROOT, "desktop-native", "internal", "app", "menus_assets")

icon = Image.open(os.path.join(ROOT, "public", "AppIcons", "alma.png")).convert("RGBA")
paper = Image.new("RGBA", icon.size, "white")
paper.alpha_composite(icon)
art = np.array(paper.convert("L").resize((512 * K, 512 * K), Image.LANCZOS))
art[: 62 * K] = art[445 * K :] = 255  # the edge of the icon's tile
art[:, : 80 * K] = art[:, 440 * K :] = 255
ink = art < 128
areas, _ = nd.label(~ink)
y, x = np.mgrid[0 : ink.shape[0], 0 : ink.shape[1]]
y, x = y / K, x / K


def at(*points):
    """The areas between the lines that hold these points of the icon."""
    ids = [int(areas[py * K, px * K]) for px, py in points]
    assert 0 not in ids, "a point is on a line: the icon's art has changed"
    return np.isin(areas, ids)


outside = at((2, 2))
face = at((272, 293))
hair = at((226, 147), (344, 215), (374, 192))
flower = ~outside & ~hair & ~ink & (y < 176) & (x > 335)
head = ~outside & (y < CROP[3])


def far(mask, px):
    """Everything more than px of the icon away from mask."""
    return nd.distance_transform_edt(~mask) > px * K


def specks(mask, least):
    """mask without its parts under least square pixels of the icon."""
    parts, n = nd.label(mask)
    sizes = nd.sum(mask, parts, range(1, n + 1)) / K / K
    return mask & ~np.isin(parts, 1 + np.flatnonzero(sizes < least))


# Light bar: all of the head is ink but the face and the flower. Gaps in the
# hair and dots on the face too small to read go.
light = head & ~face & ~flower
light |= at((182, 192), (371, 258), (287, 346)) & head
light = ~specks(~specks(light, 60), 25)

# Dark bar: the head is lit and its lines are cut out, wider than drawn: a line
# of the icon is half a pixel here. The outline goes, the bar around is dark.
lines = ink & far(outside, 4.5)
dark = head & far(lines, 1.6)
parts, _ = nd.label(dark)
keep = set(np.unique(parts[(hair | face | flower) & dark])) - {0}
dark = specks(np.isin(parts, list(keep)), 40)

for name, mask in (("almaTrayTemplate", light), ("almaTrayTemplateDark", dark)):
    x0, y0, x1, y1 = (v * K for v in CROP)
    h = HEIGHT - 2 * MARGIN
    w = round((x1 - x0) * h / (y1 - y0))
    small = Image.fromarray((mask[y0:y1, x0:x1] * 255).astype("uint8")).resize((w, h), Image.LANCZOS)
    alpha = Image.new("L", (HEIGHT, HEIGHT), 0)
    alpha.paste(small, ((HEIGHT - w) // 2, MARGIN))
    glyph = Image.new("RGBA", (HEIGHT, HEIGHT))
    glyph.putalpha(alpha)
    glyph.save(os.path.join(OUT, name + "@2x.png"), optimize=True)
