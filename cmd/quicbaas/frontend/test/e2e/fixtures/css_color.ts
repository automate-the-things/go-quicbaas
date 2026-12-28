/**
 * css_color.ts
 *
 * Reads computed CSS colors as plain sRGB "rgb(r, g, b)" strings.
 *
 * Chromium's getComputedStyle keeps oklch-authored theme colors in
 * oklch()/color() form, so a spec that parses rgb channels must normalize the
 * value first. Install INSTALL_TO_RGB with `page.addInitScript(INSTALL_TO_RGB)`
 * BEFORE the page navigates; computedRgb then reads a property of an element
 * through it.
 */

import type { Locator } from '@playwright/test';

/**
 * In-browser helper source: normalize ANY CSS color (oklch(), color(srgb …),
 * named, hex, rgb) to a plain "rgb(r, g, b)" string by rendering one pixel to a
 * canvas and reading it back. Chromium's getComputedStyle returns oklch-authored
 * theme colors in oklch()/color() form, which an rgb-only parser cannot read —
 * this collapses every format to sRGB integers. The source is injected via
 * addInitScript so each spec can call window.__toRgb(color).
 */
export const INSTALL_TO_RGB = (): void => {
  (window as unknown as { __toRgb: (c: string) => string }).__toRgb = (c: string): string => {
    const cv = document.createElement('canvas');
    cv.width = cv.height = 1;
    const ctx = cv.getContext('2d');
    if (ctx === null) return c;
    ctx.fillStyle = c;
    ctx.fillRect(0, 0, 1, 1);
    const d = ctx.getImageData(0, 0, 1, 1).data;
    return `rgb(${d[0]}, ${d[1]}, ${d[2]})`;
  };
};

/**
 * computedRgb returns the element's computed `property` as "rgb(r, g, b)".
 * INSTALL_TO_RGB must have been installed with page.addInitScript before the
 * page navigated, or window.__toRgb is undefined and the call throws.
 */
export async function computedRgb(
  locator: Locator,
  property: 'color' | 'backgroundColor',
): Promise<string> {
  return locator.evaluate((el, prop) => {
    const toRgb = (window as unknown as { __toRgb: (c: string) => string }).__toRgb;
    return toRgb(getComputedStyle(el)[prop]);
  }, property);
}
