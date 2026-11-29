// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { act } from "react-dom/test-utils"
import { createRoot, type Root } from "react-dom/client"
import type { Message } from "../../store/types"

// No backend in jsdom: stub the avatar RPC and the contact lookup. A real
// backend waveform is supplied in the fixture, so no AudioContext/fetch occurs.
vi.mock("../../../bindings/github.com/lugvitc/amazingwhats/api/api.js", () => ({
  GetCachedAvatar: vi.fn(() => Promise.resolve("")),
}))
vi.mock("../../store/useContactStore", () => ({
  useContactStore: {
    getState: () => ({ contacts: {}, getContactName: () => Promise.resolve("") }),
  },
}))
vi.mock("../../assets/svgs/chat_icons", () => ({ UserAvatar: () => null }))

import { VoiceNotePlayer } from "./VoiceNotePlayer"

const SRC = "data:audio/ogg;base64,AAAA"
const DURATION = 60

function message(): Message {
  return {
    type: 0,
    reply_to_message_id: "",
    edited: false,
    forwarded: false,
    reactions: [],
    Info: {
      ID: "voice-1",
      Timestamp: "2026-01-01T00:00:00Z",
      IsFromMe: false,
      PushName: "Sender",
      Sender: "sender@example.invalid",
      Chat: "chat@example.invalid",
    },
    Content: { audioMessage: { seconds: DURATION, waveform: [1, 2, 3, 4] } },
  }
}

let container: HTMLDivElement
let root: Root
let audio: HTMLAudioElement
let slider: HTMLCanvasElement

beforeEach(() => {
  ;(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  // jsdom has no canvas 2D context; the component handles a null context.
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue(null as never)

  container = document.createElement("div")
  document.body.appendChild(container)
  root = createRoot(container)
  act(() => {
    root.render(<VoiceNotePlayer src={SRC} message={message()} />)
  })

  audio = container.querySelector("audio") as HTMLAudioElement
  Object.defineProperty(audio, "currentTime", { value: 0, writable: true, configurable: true })
  Object.defineProperty(audio, "duration", { value: DURATION, configurable: true })

  slider = container.querySelector('[role="slider"]') as HTMLCanvasElement
  Object.defineProperty(slider, "getBoundingClientRect", {
    configurable: true,
    value: () => ({
      left: 0,
      top: 0,
      right: 100,
      bottom: 28,
      width: 100,
      height: 28,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    }),
  })
  Object.assign(slider, {
    setPointerCapture: vi.fn(),
    releasePointerCapture: vi.fn(),
    hasPointerCapture: vi.fn(() => true),
  })
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
  vi.restoreAllMocks()
})

function key(k: string, init: KeyboardEventInit = {}) {
  act(() => {
    slider.dispatchEvent(
      new KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true, ...init }),
    )
  })
}

function pointer(type: string, clientX: number) {
  act(() => {
    slider.dispatchEvent(
      new MouseEvent(type, { bubbles: true, cancelable: true, clientX }),
    )
  })
}

function lostPointerCapture() {
  act(() => {
    slider.dispatchEvent(new Event("lostpointercapture", { bubbles: true }))
  })
}

function now(): string | null {
  return slider.getAttribute("aria-valuenow")
}

describe("VoiceNotePlayer waveform slider", () => {
  it("declares touch-action: none so drags do not scroll the page", () => {
    const hasClass = slider.className.split(/\s+/).includes("touch-none")
    const hasInlineStyle = slider.style.touchAction === "none"
    expect(hasClass || hasInlineStyle).toBe(true)
  })

  it("seeks with arrow keys and Home/End, updating aria-valuenow and audio.currentTime", () => {
    expect(now()).toBe("0")

    key("ArrowRight")
    expect(audio.currentTime).toBe(5)
    expect(now()).toBe("5")

    key("ArrowRight", { shiftKey: true })
    expect(audio.currentTime).toBe(15)
    expect(now()).toBe("15")

    key("ArrowLeft")
    expect(audio.currentTime).toBe(10)
    expect(now()).toBe("10")

    key("Home")
    expect(audio.currentTime).toBe(0)
    expect(now()).toBe("0")

    key("End")
    expect(audio.currentTime).toBe(DURATION)
    expect(now()).toBe(String(DURATION))
  })

  it("pointercancel ends dragging: later pointer moves no longer seek", () => {
    pointer("pointerdown", 50) // 50% => 30s
    expect(now()).toBe("30")

    pointer("pointermove", 100) // 100% => 60s
    expect(now()).toBe("60")

    act(() => {
      slider.dispatchEvent(new Event("pointercancel", { bubbles: true }))
    })

    pointer("pointermove", 0)
    expect(now()).toBe("60")
    expect(audio.currentTime).toBe(DURATION)
  })

  it("lostpointercapture ends dragging: later pointer moves no longer seek", () => {
    pointer("pointerdown", 50) // 50% => 30s
    expect(now()).toBe("30")

    pointer("pointermove", 0) // 0% => 0s
    expect(now()).toBe("0")

    lostPointerCapture()

    pointer("pointermove", 100)
    expect(now()).toBe("0")
    expect(audio.currentTime).toBe(0)
  })
})
