# Kura brand

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../images/logo-dark.svg">
  <img alt="Kura" src="../images/logo-light.svg" height="64">
</picture>

## Idea

A kura is a Japanese storehouse with thick white walls, where a family kept what
mattered. Its heavy doors have stepped edges that fit into each other, so the
closed door leaves no straight gap.

The mark is that seam: two leaves that meet along a staircase and close into one
square. Kura does the same with issues and wiki pages.

## Files

| File | Use |
|---|---|
| `mark.svg` | Mark in colour, for light backgrounds |
| `mark-mono.svg` | Mark in one colour; inline it and it takes the text colour |
| `favicon.svg` | Browser tab; follows the system's light or dark setting |
| `app-icon.svg` | Source for app icons, square with no rounded corners |
| `apple-touch-icon.png` | 180 px, square; iOS rounds the corners |
| `icon-192.png`, `icon-512.png` | Web manifest icons with their own rounded corners |
| `icon-maskable-512.png` | Web manifest icon with `"purpose": "maskable"` |
| `../images/logo-light.svg`, `../images/logo-dark.svg` | Mark and name, for light and dark backgrounds |
| `../images/social.svg`, `../images/social.png` | Link preview, 1280 x 640 |

## Size and clear space

- The mark is drawn on a 16 by 16 grid, two units per cell. Every straight edge
  lies on a whole pixel at 16, 32, 48 and 64 px, so prefer those sizes.
- Smallest size: 16 px for the mark, 24 px high for the logo.
- Keep free space of at least a quarter of the mark's width on every side.
- The name is set in Geist SemiBold and stored as outlines. Geist is licensed
  under the SIL Open Font License 1.1.

## Colours

The back leaf is the upper left one, the front leaf the lower right one.

| Name | Hex | oklch | Used for |
|---|---|---|---|
| Indigo | `#3b39a6` | `0.42 0.17 277` | Front leaf on light, app icon background |
| Indigo mid | `#7882e0` | `0.64 0.14 277` | Back leaf on light and dark |
| Indigo pale | `#b6c0fb` | `0.82 0.085 277` | Front leaf on dark, back leaf on the app icon |
| White | `#ffffff` | `1 0 0` | Light background, front leaf on the app icon |
| Ink | `#18181b` | `0.21 0.006 285.9` | Name on light |
| Paper | `#f0f0f1` | `0.955 0.001 286.4` | Name on dark |
| Night | `#0c0c0e` | `0.155 0.004 285.8` | Dark background |

Contrast, calculated from the hex values with the WCAG 2 formula. Graphics need
3:1, body text 4.5:1.

| Colour | On white | On night | On indigo |
|---|---|---|---|
| Indigo | 9.04 | 2.16 | - |
| Indigo mid | 3.46 | 5.65 | 2.61 |
| Indigo pale | 1.76 | 11.09 | 5.13 |
| White | - | 19.54 | 9.04 |
| Ink | 17.72 | 1.10 | 1.96 |
| Paper | 1.14 | 17.16 | 7.94 |

Indigo mid is for shapes only. It is too light for body text on white.

## Do

- Use the one-colour mark when only one ink is available or the background is
  neither white nor near black.
- Use `logo-dark.svg` on dark backgrounds, not `logo-light.svg`.
- Write the name as "Kura" in running text.

## Do not

- Rotate, mirror, stretch or outline the mark, or change the width of the seam.
- Fill the seam. It always shows the background.
- Use `mark.svg` on dark backgrounds; its front leaf reaches only 2.16:1 there.
- Add gradients, shadows or other colours.
- Set the name in another typeface.
