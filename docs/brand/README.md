# Kura brand

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../images/logo-dark.svg">
  <img alt="Kura" src="../images/logo-light.svg" height="75">
</picture>

## Idea

A kura is a Japanese storehouse with thick walls and heavy, stepped doors. The
mark is its doorway seen from above, with both doors swung open to form a K.

## Files

| File | Use |
|---|---|
| `mark.svg` | Mark in black, for light backgrounds |
| `mark-mono.svg` | Inline it and it takes the text colour |
| `favicon.svg` | Browser tab; follows light and dark, with its own drawing at 16 px |
| `app-icon.svg` | Source for app icons, square |
| `apple-touch-icon.png` | 180 px, square; iOS rounds the corners |
| `icon-192.png`, `icon-512.png` | Web manifest icons with rounded corners |
| `icon-maskable-512.png` | Web manifest icon with `"purpose": "maskable"` |
| `../images/logo-light.svg`, `../images/logo-dark.svg` | Logo for light and dark backgrounds |
| `../images/social.svg`, `../images/social.png` | Link preview, 1280 x 640 |

The favicon, the PNG icons and `social.png` are also in `web/public`. Change both copies together.

## Clear space and sizes

- Keep free space of at least the width of the wall, a third of the mark's
  height, on every side.
- Smallest size: 16 px for the icon, 20 px high for the mark and the logo.
- The walls lie on whole pixels when the mark is 24, 48, 72 or 96 px high.
- The K is the first letter of the logo. Do not put the mark next to it. In
  running text, write "Kura".

## Colours

Black, white and neutral grays. In the interface, colour only carries meaning:
status, priority, labels, projects and errors.

| Name | Hex | On white | On `#141414` |
|---|---|---|---|
| Black | `#000000` | 21.00 | 1.14 |
| Ink | `#141414` | 18.42 | - |
| Gray | `#6B6B6B` | 5.33 | 3.46 |
| Line | `#E3E3E3` | 1.28 | 14.35 |
| White | `#FFFFFF` | - | 18.42 |

Contrast is calculated with the WCAG 2 formula. Text needs 4.5:1, controls 3:1.
Gray is for text on white only, and Line is for separators only.

Do not rotate, stretch or outline the mark, fill the doorway, or add colours,
gradients or shadows.
