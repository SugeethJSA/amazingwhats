import { describe, it, expect, vi } from "vitest"
import { mediaBox, videoPlayButton } from "./MediaContent"

// Rendered bounds mirrored from MediaContent: min-w 300, max-w 330, max-h 400.
describe("mediaBox", () => {
  it("returns null when dimensions are missing or invalid", () => {
    expect(mediaBox(undefined, undefined)).toBeNull()
    expect(mediaBox(0, 100)).toBeNull()
    expect(mediaBox(100, 0)).toBeNull()
    expect(mediaBox(-5, 10)).toBeNull()
  })

  it("scales large square images down to the max width", () => {
    expect(mediaBox(1000, 1000)).toEqual({ width: 330, height: 330 })
  })

  it("clamps tall images to max height then widens to min width", () => {
    // 500x4000 -> height-limited to 50x400 -> widened to 300, height clamped.
    expect(mediaBox(500, 4000)).toEqual({ width: 300, height: 400 })
  })

  it("keeps very wide images at their scaled height", () => {
    // 4000x500 -> width-limited: 330 x ~41
    const box = mediaBox(4000, 500)
    expect(box?.width).toBe(330)
    expect(box?.height).toBe(41)
  })

  it("widens small images to the min width, scaling height", () => {
    // 100x100 renders at min-width 300; height follows to 300.
    expect(mediaBox(100, 100)).toEqual({ width: 300, height: 300 })
  })

  it("leaves mid-size images within bounds untouched", () => {
    expect(mediaBox(320, 200)).toEqual({ width: 320, height: 200 })
  })
})

describe("videoPlayButton", () => {
  it("is a focusable, named button that activates the real open handler", () => {
    const openVideo = vi.fn()
    const el = videoPlayButton(openVideo)

    // A real <button type="button"> is in the tab order and Enter/Space fire
    // the same click handler as a mouse click; not disabled, no tabindex=-1.
    expect(el.type).toBe("button")
    expect(el.props.type).toBe("button")
    expect(el.props.tabIndex).toBeUndefined()
    expect(el.props.disabled).toBeUndefined()
    expect(el.props["aria-label"]).toBe("Play video")

    // Activation runs the same handler as the parent preview and does not
    // bubble, so the lightbox is not opened twice.
    const stopPropagation = vi.fn()
    el.props.onClick({ stopPropagation })
    expect(stopPropagation).toHaveBeenCalledOnce()
    expect(openVideo).toHaveBeenCalledOnce()

    // The SVG stays decorative; the button carries the accessible name.
    expect(el.props.children.props["aria-hidden"]).toBe("true")
  })
})
