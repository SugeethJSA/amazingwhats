import { useEffect, useId, useRef, useState } from "react"
import type { ReactNode, ButtonHTMLAttributes, InputHTMLAttributes } from "react"
import clsx from "clsx"
import ToggleButton from "./ToggleButton"

/* Modern settings design primitives used across every settings screen.
   Cards, rows, segmented/menu selects, inputs and buttons share the same
   design tokens as the rest of the app (light/dark aware). */

const cardCls =
  "rounded-2xl border border-black/[0.06] dark:border-white/[0.08] bg-light-bg dark:bg-dark-secondary shadow-[0_1px_2px_rgba(0,0,0,0.04)] overflow-hidden"

export function ChevronIcon({ className = "" }: { className?: string }) {
  return (
    <svg
      viewBox="0 0 24 24"
      width="18"
      height="18"
      fill="currentColor"
      className={clsx("transition-transform duration-200", className)}
    >
      <path d="M7.41 8.59 12 13.17l4.59-4.58L18 10l-6 6-6-6z" />
    </svg>
  )
}

export function CheckIcon({ className = "" }: { className?: string }) {
  return (
    <svg viewBox="0 0 24 24" width="16" height="16" fill="currentColor" className={className}>
      <path d="M9 16.17 4.83 12l-1.42 1.41L9 19 21 7l-1.41-1.41z" />
    </svg>
  )
}

export function SettingsCard({ children, className }: { children: ReactNode; className?: string }) {
  return <div className={clsx(cardCls, className)}>{children}</div>
}

/** A card whose children are rows separated by subtle dividers. */
export function RowList({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <SettingsCard className={className}>
      <div className="divide-y divide-black/[0.04] dark:divide-white/[0.06]">{children}</div>
    </SettingsCard>
  )
}

/** A real section heading, used to group related settings. Not an eyebrow label. */
export function SettingsSection({
  title,
  children,
  className,
}: {
  title: string
  children: ReactNode
  className?: string
}) {
  return (
    <section className={clsx("flex flex-col gap-2", className)}>
      <h3 className="text-[15px] font-semibold text-light-text dark:text-dark-text">{title}</h3>
      {children}
    </section>
  )
}

export function SettingRow({
  title,
  description,
  icon,
  control,
  onClick,
  danger,
  hint,
  pressed,
  selected,
}: {
  title: string
  description?: string
  icon?: ReactNode
  control?: ReactNode
  onClick?: () => void
  danger?: boolean
  /** Honest secondary note, e.g. why a control is unavailable. */
  hint?: string
  /** Set when the row is a toggle-style action. */
  pressed?: boolean
  /** Set when the row represents the current selection in a list. */
  selected?: boolean
}) {
  const clickable = Boolean(onClick)
  return (
    <div
      role={clickable ? "button" : undefined}
      tabIndex={clickable ? 0 : undefined}
      aria-pressed={pressed === undefined ? undefined : pressed}
      aria-current={selected ? "true" : undefined}
      onClick={onClick}
      onKeyDown={
        clickable
          ? e => {
              if (e.key === "Enter" || e.key === " ") {
                e.preventDefault()
                onClick?.()
              }
            }
          : undefined
      }
      className={clsx(
        "flex items-center gap-3 px-4 py-3.5",
        clickable &&
          "cursor-pointer transition-colors hover:bg-black/[0.03] dark:hover:bg-white/[0.04]",
      )}
    >
      {icon && (
        <div
          className={clsx(
            "flex h-10 w-10 shrink-0 items-center justify-center rounded-xl",
            danger
              ? "bg-danger-tint text-danger-ink dark:bg-red-500/10 dark:text-red-400"
              : "bg-black/[0.04] text-light-muted dark:bg-white/[0.06] dark:text-dark-muted",
          )}
        >
          {icon}
        </div>
      )}
      <div className="min-w-0 flex-1">
        <div
          className={clsx(
            "text-[15px] font-medium",
            danger ? "text-danger-ink dark:text-red-400" : "text-light-text dark:text-dark-text",
          )}
        >
          {title}
        </div>
        {description && (
          <div className="mt-0.5 text-[13px] leading-snug text-light-muted dark:text-dark-muted">
            {description}
          </div>
        )}
        {hint && (
          <div className="mt-1 text-[12px] font-medium text-light-muted dark:text-dark-muted">
            {hint}
          </div>
        )}
      </div>
      {control && <div className="flex shrink-0 items-center">{control}</div>}
      {clickable && !control && (
        <ChevronIcon className="text-light-muted/60 dark:text-dark-muted/60" />
      )}
    </div>
  )
}

/** Convenience wrapper: a SettingRow bound to the app's toggle component. */
export function SwitchRow({
  title,
  description,
  icon,
  enabled,
  onToggle,
  disabled,
  hint,
}: {
  title: string
  description?: string
  icon?: ReactNode
  enabled: boolean
  onToggle: () => void
  disabled?: boolean
  hint?: string
}) {
  return (
    <SettingRow
      title={title}
      description={description}
      icon={icon}
      hint={hint}
      control={
        <ToggleButton
          isEnabled={enabled}
          onToggle={onToggle}
          ariaLabel={title}
          disabled={disabled}
        />
      }
    />
  )
}

/** Button-triggered listbox with full keyboard navigation (ARIA listbox pattern). */
export function SelectMenu<T extends string>({
  value,
  options,
  onChange,
  disabled,
  className,
  ariaLabel,
}: {
  value: T
  options: { value: T; label: string }[]
  onChange: (value: T) => void
  disabled?: boolean
  className?: string
  ariaLabel?: string
}) {
  const [open, setOpen] = useState(false)
  const [activeIndex, setActiveIndex] = useState(0)
  const ref = useRef<HTMLDivElement>(null)
  const triggerRef = useRef<HTMLButtonElement>(null)
  const listRef = useRef<HTMLDivElement>(null)
  const listId = useId()

  const menuLabel = ariaLabel ?? "Select an option"
  const current = options.find(o => o.value === value)
  // Guard against options changing while the menu is open.
  const active = options.length === 0 ? 0 : Math.min(activeIndex, options.length - 1)
  const optionId = (index: number) => `${listId}-option-${index}`

  const openAt = (index: number) => {
    if (disabled || options.length === 0) return
    setActiveIndex(Math.max(0, Math.min(index, options.length - 1)))
    setOpen(true)
  }

  const select = (next: T) => {
    onChange(next)
    setOpen(false)
    triggerRef.current?.focus()
  }

  // The listbox itself takes focus; aria-activedescendant marks the current
  // option, so options never enter the tab order (only the trigger does).
  useEffect(() => {
    if (open) listRef.current?.focus()
  }, [open])

  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false)
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return
      setOpen(false)
      triggerRef.current?.focus()
    }
    document.addEventListener("mousedown", onDown)
    document.addEventListener("keydown", onKey)
    return () => {
      document.removeEventListener("mousedown", onDown)
      document.removeEventListener("keydown", onKey)
    }
  }, [open])

  return (
    <div ref={ref} className={clsx("relative shrink-0", className)}>
      <button
        ref={triggerRef}
        type="button"
        aria-label={menuLabel}
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-controls={open ? listId : undefined}
        onClick={() => {
          if (open) {
            setOpen(false)
          } else {
            const selected = options.findIndex(o => o.value === value)
            openAt(selected >= 0 ? selected : 0)
          }
        }}
        onKeyDown={e => {
          if (disabled || open || options.length === 0) return
          const selected = options.findIndex(o => o.value === value)
          // Enter/Space are left to the native button click; arrows open the
          // listbox directly onto a specific option.
          if (e.key === "ArrowDown") {
            e.preventDefault()
            openAt(selected >= 0 ? selected : 0)
          } else if (e.key === "ArrowUp") {
            e.preventDefault()
            openAt(options.length - 1)
          }
        }}
        disabled={disabled}
        className={clsx(
          "flex min-h-8 items-center gap-1 rounded-lg px-2.5 py-1.5 text-[13px] font-medium transition-colors",
          "bg-black/[0.04] text-light-text hover:bg-black/[0.08]",
          "dark:bg-white/[0.06] dark:text-dark-text dark:hover:bg-white/[0.1]",
          disabled && "cursor-not-allowed opacity-40",
        )}
      >
        <span className="max-w-48 truncate">{current?.label ?? ""}</span>
        <ChevronIcon className={clsx("fill-current", open && "rotate-180")} />
      </button>

      {open && (
        <div
          ref={listRef}
          id={listId}
          role="listbox"
          aria-label={menuLabel}
          aria-activedescendant={options.length ? optionId(active) : undefined}
          tabIndex={-1}
          onKeyDown={e => {
            if (options.length === 0) return
            switch (e.key) {
              case "ArrowDown":
                e.preventDefault()
                setActiveIndex(i => (Math.min(i, options.length - 1) + 1) % options.length)
                break
              case "ArrowUp":
                e.preventDefault()
                setActiveIndex(
                  i => (Math.min(i, options.length - 1) - 1 + options.length) % options.length,
                )
                break
              case "Home":
                e.preventDefault()
                setActiveIndex(0)
                break
              case "End":
                e.preventDefault()
                setActiveIndex(options.length - 1)
                break
              case "Enter":
              case " ":
                e.preventDefault()
                select(options[active].value)
                break
              case "Tab":
                // Don't trap focus. Move back to the tabbable trigger first so
                // the default Tab continues from there, not from the listbox
                // that is about to unmount.
                triggerRef.current?.focus()
                setOpen(false)
                break
            }
          }}
          className={clsx(
            "absolute z-50 mt-1.5 min-w-40 overflow-hidden rounded-xl border border-black/[0.06] dark:border-white/[0.1]",
            "bg-light-bg dark:bg-dark-elevated shadow-xl shadow-black/10",
            "settings-menu-pop origin-top",
          )}
        >
          {options.map((o, i) => (
            <div
              key={o.value}
              id={optionId(i)}
              role="option"
              aria-selected={o.value === value}
              onClick={() => select(o.value)}
              onMouseEnter={() => setActiveIndex(i)}
              className={clsx(
                "flex min-h-9 w-full cursor-pointer items-center justify-between gap-3 px-3.5 py-2 text-left text-[13px] transition-colors",
                "hover:bg-black/[0.04] dark:hover:bg-white/[0.06]",
                i === active && "bg-black/[0.04] dark:bg-white/[0.06]",
                o.value === value
                  ? "text-light-text dark:text-dark-text"
                  : "text-light-muted dark:text-dark-muted",
              )}
            >
              <span>{o.label}</span>
              {o.value === value && <CheckIcon />}
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

interface TextFieldProps extends InputHTMLAttributes<HTMLInputElement> {
  label?: string
  wrapperClassName?: string
}

export function TextField({ label, wrapperClassName, className, ...props }: TextFieldProps) {
  return (
    <label className={clsx("block min-w-0 flex-1", wrapperClassName)}>
      {label && (
        <span className="mb-1.5 block text-[12px] font-semibold uppercase tracking-wide text-light-muted dark:text-dark-muted">
          {label}
        </span>
      )}
      <input
        {...props}
        className={clsx(
          "w-full rounded-xl border border-black/[0.08] dark:border-white/[0.1] bg-light-bg dark:bg-transparent",
          "px-3 py-2 text-sm text-light-text dark:text-dark-text placeholder:text-light-muted dark:placeholder:text-dark-muted",
          "transition-colors",
          className,
        )}
      />
    </label>
  )
}

type ActionVariant = "primary" | "neutral" | "danger" | "ghost"

const actionVariants: Record<ActionVariant, string> = {
  primary: "bg-green text-action-ink hover:bg-green-hover disabled:hover:bg-green",
  neutral:
    "bg-black/[0.05] text-light-text hover:bg-black/[0.09] dark:bg-white/[0.08] dark:text-dark-text dark:hover:bg-white/[0.13]",
  danger: "bg-danger text-white hover:bg-red-600 disabled:hover:bg-danger",
  ghost:
    "text-light-muted hover:text-light-text hover:bg-black/[0.04] dark:text-dark-muted dark:hover:text-dark-text dark:hover:bg-white/[0.06]",
}

interface ActionButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ActionVariant
}

export function ActionButton({
  variant = "primary",
  className,
  children,
  ...props
}: ActionButtonProps) {
  return (
    <button
      {...props}
      className={clsx(
        "inline-flex min-h-9 shrink-0 items-center gap-1.5 rounded-xl px-4 py-2 text-sm font-semibold transition-colors",
        "disabled:cursor-not-allowed disabled:opacity-40",
        actionVariants[variant],
        className,
      )}
    >
      {children}
    </button>
  )
}

export function StatusBanner({
  tone = "success",
  children,
}: {
  tone?: "success" | "error" | "info"
  children: ReactNode
}) {
  return (
    <div
      className={clsx(
        "rounded-xl px-3.5 py-2.5 text-[13px] font-medium animate-slide-up",
        tone === "success" && "bg-green/10 text-green-deep dark:text-green-light",
        tone === "error" && "bg-danger-tint text-danger-ink dark:text-red-400",
        tone === "info" && "bg-blue-500/10 text-link-ink dark:text-blue-400",
      )}
    >
      {children}
    </div>
  )
}

export function PageHeader({
  icon,
  title,
  description,
}: {
  icon: ReactNode
  title: string
  description?: string
}) {
  return (
    <div className="mb-5 flex items-center gap-3.5">
      <div className="flex h-11 w-11 shrink-0 items-center justify-center rounded-2xl bg-green/10 text-green">
        {icon}
      </div>
      <div className="min-w-0">
        <h1 className="text-lg font-semibold tracking-tight text-light-text dark:text-dark-text">
          {title}
        </h1>
        {description && (
          <p className="truncate text-[13px] text-light-muted dark:text-dark-muted">
            {description}
          </p>
        )}
      </div>
    </div>
  )
}
