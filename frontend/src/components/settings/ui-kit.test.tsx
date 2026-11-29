// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { act } from "react-dom/test-utils"
import { createRoot, type Root } from "react-dom/client"
import type { ReactElement } from "react"

// ToggleButton pulls in GSAP/ease stores; irrelevant to SelectMenu's listbox
// keyboard contract.
vi.mock("./ToggleButton", () => ({ default: () => null }))

import { SelectMenu } from "./ui-kit"

const options = [
  { value: "one", label: "One" },
  { value: "two", label: "Two" },
  { value: "three", label: "Three" },
]

let container: HTMLDivElement
let root: Root

beforeEach(() => {
  ;(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  container = document.createElement("div")
  document.body.appendChild(container)
  root = createRoot(container)
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
})

function render(ui: ReactElement) {
  act(() => {
    root.render(ui)
  })
}

function click(el: Element) {
  act(() => {
    el.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }))
  })
}

function key(el: Element, k: string, init: KeyboardEventInit = {}) {
  act(() => {
    el.dispatchEvent(
      new KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true, ...init }),
    )
  })
}

function mountMenu(value = "two", onChange = vi.fn()) {
  render(
    <SelectMenu value={value} options={options} onChange={onChange} ariaLabel="Order" />,
  )
  const trigger = container.querySelector('button[aria-label="Order"]') as HTMLButtonElement
  return { trigger, onChange }
}

function openListbox(trigger: HTMLButtonElement): HTMLDivElement {
  click(trigger)
  return container.querySelector('[role="listbox"]') as HTMLDivElement
}

function getOptions(list: HTMLElement): HTMLElement[] {
  return Array.from(list.querySelectorAll<HTMLElement>('[role="option"]'))
}

function activeId(list: HTMLElement): string | null {
  return list.getAttribute("aria-activedescendant")
}

describe("SelectMenu listbox keyboard behavior", () => {
  it("focuses the listbox on open and points aria-activedescendant at the selected option", () => {
    const { trigger } = mountMenu()
    const list = openListbox(trigger)
    const opts = getOptions(list)

    expect(list).toBeTruthy()
    expect(document.activeElement).toBe(list)
    expect(activeId(list)).toBe(opts[1].id)
  })

  it("wraps ArrowDown and ArrowUp and tracks the active option", () => {
    const { trigger } = mountMenu()
    const list = openListbox(trigger)
    const opts = getOptions(list)

    key(list, "ArrowDown") // 1 -> 2
    expect(activeId(list)).toBe(opts[2].id)
    key(list, "ArrowDown") // 2 -> 0 (wrap)
    expect(activeId(list)).toBe(opts[0].id)
    key(list, "ArrowUp") // 0 -> 2 (wrap)
    expect(activeId(list)).toBe(opts[2].id)
  })

  it("Home and End jump to the first and last option", () => {
    const { trigger } = mountMenu()
    const list = openListbox(trigger)
    const opts = getOptions(list)

    key(list, "Home")
    expect(activeId(list)).toBe(opts[0].id)
    key(list, "End")
    expect(activeId(list)).toBe(opts[2].id)
  })

  it("Enter and Space select the active option, close, and restore trigger focus", () => {
    const { trigger, onChange } = mountMenu()
    const list = openListbox(trigger)
    key(list, "ArrowDown") // active -> "three"
    key(list, "Enter")

    expect(onChange).toHaveBeenCalledWith("three")
    expect(container.querySelector('[role="listbox"]')).toBeNull()
    expect(document.activeElement).toBe(trigger)

    const second = openListbox(trigger)
    key(second, "Home")
    key(second, " ")
    expect(onChange).toHaveBeenLastCalledWith("one")
    expect(container.querySelector('[role="listbox"]')).toBeNull()
    expect(document.activeElement).toBe(trigger)
  })

  it("Escape closes without selecting and returns focus to the trigger", () => {
    const { trigger, onChange } = mountMenu()
    const list = openListbox(trigger)
    key(list, "ArrowDown")
    key(list, "Escape")

    expect(container.querySelector('[role="listbox"]')).toBeNull()
    expect(onChange).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(trigger)
  })

  it("keeps options out of the tab order", () => {
    const { trigger } = mountMenu()
    const list = openListbox(trigger)
    const opts = getOptions(list)

    expect(opts).toHaveLength(options.length)
    expect(opts.filter(o => o.tabIndex >= 0)).toHaveLength(0)
    expect(list.tabIndex).toBe(-1)
  })

  it("still selects on mouse click", () => {
    const { trigger, onChange } = mountMenu()
    const list = openListbox(trigger)
    const opts = getOptions(list)

    click(opts[0])
    expect(onChange).toHaveBeenCalledWith("one")
    expect(container.querySelector('[role="listbox"]')).toBeNull()
    expect(document.activeElement).toBe(trigger)
  })
})
