// 基础 UI 原语：严格对齐 elwina-design/elwina-ui.css 与 DESIGN.md 第 5 节。
// 原则：平面、1px 边线分层、阴影仅给浮层（弹窗/Toast）；悬停变浅紫底与浅紫边，不位移不放大。
import { useEffect } from 'react'
import { cn } from '../lib/utils'
import { IconX } from './icons'
import type {
  ButtonHTMLAttributes,
  HTMLAttributes,
  InputHTMLAttributes,
  ReactNode,
  SelectHTMLAttributes,
} from 'react'

export function Card({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      className={cn(
        'rounded-lg border border-[var(--e-border)] bg-[var(--e-surface)] text-[var(--e-text)]',
        className,
      )}
      {...props}
    />
  )
}

export function CardHeader({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return <div className={cn('flex flex-col gap-1 px-5 pt-5 pb-3', className)} {...props} />
}

export function CardTitle({ className, ...props }: HTMLAttributes<HTMLHeadingElement>) {
  return (
    <h2
      className={cn('text-[16px] font-semibold leading-snug text-[var(--e-text)]', className)}
      {...props}
    />
  )
}

export function CardDesc({ className, ...props }: HTMLAttributes<HTMLParagraphElement>) {
  return <p className={cn('text-[13px] text-[var(--e-muted)]', className)} {...props} />
}

export function CardContent({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return <div className={cn('px-5 pb-5 pt-0', className)} {...props} />
}

type ButtonVariant = 'default' | 'accent' | 'outline' | 'ghost' | 'destructive'
type ButtonSize = 'default' | 'sm' | 'lg' | 'icon'

const buttonVariants: Record<ButtonVariant, string> = {
  default:
    'border-transparent bg-[var(--e-primary)] text-[var(--e-on-primary)] hover:bg-[var(--e-primary-hover)]',
  accent:
    'border-transparent bg-[var(--e-accent)] text-[var(--e-on-accent)] hover:bg-[var(--e-accent-hover)]',
  outline:
    'border-[var(--e-border)] bg-[var(--e-surface)] text-[var(--e-text)] hover:border-[var(--e-primary-ring)] hover:bg-[var(--e-primary-soft)] hover:text-[var(--e-primary)]',
  ghost:
    'border-transparent bg-transparent text-[var(--e-text)] hover:bg-[var(--e-subtle)]',
  destructive:
    'border-transparent bg-[var(--e-danger)] text-white hover:opacity-90',
}

const buttonSizes: Record<ButtonSize, string> = {
  default: 'h-9 px-4 text-[14px]',
  sm: 'h-8 px-3 text-[13px]',
  lg: 'h-10 px-6 text-[15px]',
  icon: 'h-9 w-9 p-0',
}

export function Button({
  className,
  variant = 'default',
  size = 'default',
  type = 'button',
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & { variant?: ButtonVariant; size?: ButtonSize }) {
  return (
    <button
      type={type}
      className={cn(
        'inline-flex items-center justify-center gap-2 whitespace-nowrap rounded-md border font-medium leading-none transition-colors duration-150',
        'disabled:pointer-events-none disabled:opacity-50',
        buttonVariants[variant],
        buttonSizes[size],
        className,
      )}
      {...props}
    />
  )
}

export function Input({ className, ...props }: InputHTMLAttributes<HTMLInputElement>) {
  return (
    <input
      className={cn(
        'flex h-9 w-full rounded-md border border-[var(--e-border)] bg-[var(--e-surface)] px-3 text-[14px] text-[var(--e-text)] transition-colors duration-150',
        'placeholder:text-[var(--e-muted)] placeholder:opacity-80',
        'hover:border-[var(--e-primary-ring)]',
        'focus:border-[var(--e-primary)] focus:outline-none',
        'disabled:cursor-not-allowed disabled:bg-[var(--e-subtle)] disabled:opacity-70',
        className,
      )}
      {...props}
    />
  )
}

export function Select({
  className,
  children,
  ...props
}: SelectHTMLAttributes<HTMLSelectElement> & { children: ReactNode }) {
  return (
    <select
      className={cn(
        'e-select-arrow block h-9 w-full appearance-none rounded-md border border-[var(--e-border)] bg-[var(--e-surface)] py-0 pl-3 pr-8 text-[14px] leading-[34px] text-[var(--e-text)] transition-colors duration-150',
        'hover:border-[var(--e-primary-ring)] focus:border-[var(--e-primary)] focus:outline-none',
        'disabled:cursor-not-allowed disabled:opacity-60',
        className,
      )}
      {...props}
    >
      {children}
    </select>
  )
}

export function Label({ className, ...props }: HTMLAttributes<HTMLLabelElement>) {
  return (
    <label
      className={cn('text-[13px] font-semibold text-[var(--e-text)]', className)}
      {...props}
    />
  )
}

export type BadgeTone = 'primary' | 'accent' | 'outline' | 'success' | 'warning' | 'destructive'

export function Badge({
  className,
  tone = 'outline',
  ...props
}: HTMLAttributes<HTMLSpanElement> & { tone?: BadgeTone }) {
  const tones: Record<BadgeTone, string> = {
    primary: 'border-transparent bg-[var(--e-primary-soft)] text-[var(--e-primary)]',
    accent: 'border-transparent bg-[var(--e-accent-soft)] text-[var(--e-cyan-text)]',
    outline: 'border-[var(--e-border)] bg-transparent text-[var(--e-muted)]',
    success:
      'border-transparent bg-[color-mix(in_srgb,var(--e-success)_13%,transparent)] text-[var(--e-success)]',
    warning:
      'border-transparent bg-[color-mix(in_srgb,var(--e-warning)_14%,transparent)] text-[var(--e-warning)]',
    destructive:
      'border-transparent bg-[color-mix(in_srgb,var(--e-danger)_12%,transparent)] text-[var(--e-danger)]',
  }
  return (
    <span
      className={cn(
        'inline-flex h-[22px] items-center gap-1 whitespace-nowrap rounded-full border px-2 text-[12px] font-semibold leading-normal',
        tones[tone],
        className,
      )}
      {...props}
    />
  )
}

export function Field({
  label,
  children,
  hint,
  error,
}: {
  label: string
  children: ReactNode
  hint?: string
  error?: string
}) {
  return (
    <div className="flex flex-col gap-1.5">
      <Label>{label}</Label>
      {children}
      {error ? (
        <p className="text-[12px] text-[var(--e-danger)]">{error}</p>
      ) : (
        hint && <p className="text-[12px] text-[var(--e-muted)]">{hint}</p>
      )}
    </div>
  )
}

export function Segmented<T extends string>({
  value,
  options,
  onChange,
}: {
  value: T
  options: Array<{ value: T; label: string }>
  onChange: (v: T) => void
}) {
  return (
    <div
      role="group"
      className="inline-flex max-w-full flex-wrap items-center gap-0.5 rounded-md bg-[var(--e-subtle)] p-[3px]"
    >
      {options.map((opt) => {
        const active = value === opt.value
        return (
          <button
            key={opt.value}
            type="button"
            aria-pressed={active}
            onClick={() => onChange(opt.value)}
            className={cn(
              'h-7 shrink-0 rounded-[4px] px-3 text-[13px] font-medium transition-colors duration-150',
              active
                ? 'bg-[var(--e-surface)] text-[var(--e-primary)] shadow-[var(--e-shadow-sm)]'
                : 'text-[var(--e-muted)] hover:text-[var(--e-text)]',
            )}
          >
            {opt.label}
          </button>
        )
      })}
    </div>
  )
}

export function Alert({
  tone = 'info',
  title,
  children,
  action,
}: {
  tone?: 'info' | 'success' | 'warning' | 'danger'
  title?: string
  children: ReactNode
  action?: ReactNode
}) {
  const styles = {
    info: {
      box: 'border-[color-mix(in_srgb,var(--e-info)_35%,var(--e-border))] bg-[var(--e-accent-soft)]',
      dot: 'bg-[var(--e-info)]',
    },
    success: {
      box: 'border-[color-mix(in_srgb,var(--e-success)_35%,var(--e-border))] bg-[color-mix(in_srgb,var(--e-success)_8%,var(--e-surface))]',
      dot: 'bg-[var(--e-success)]',
    },
    warning: {
      box: 'border-[color-mix(in_srgb,var(--e-warning)_40%,var(--e-border))] bg-[color-mix(in_srgb,var(--e-warning)_9%,var(--e-surface))]',
      dot: 'bg-[var(--e-warning)]',
    },
    danger: {
      box: 'border-[color-mix(in_srgb,var(--e-danger)_35%,var(--e-border))] bg-[color-mix(in_srgb,var(--e-danger)_7%,var(--e-surface))]',
      dot: 'bg-[var(--e-danger)]',
    },
  }[tone]

  return (
    <div
      className={cn(
        'flex items-start justify-between gap-3 rounded-lg border px-4 py-3 text-[14px]',
        styles.box,
      )}
    >
      <div className="flex items-start gap-2.5">
        <span className={cn('mt-2 h-2 w-2 shrink-0 rounded-full', styles.dot)} />
        <div className="min-w-0">
          {title && <strong className="block font-semibold text-[var(--e-text)]">{title}</strong>}
          <div className="text-[13px] text-[var(--e-text)]">{children}</div>
        </div>
      </div>
      {action && <div className="shrink-0">{action}</div>}
    </div>
  )
}

export function EmptyState({
  title,
  description,
  action,
}: {
  title: string
  description: string
  action?: ReactNode
}) {
  return (
    <div className="flex flex-col items-center justify-center gap-2 rounded-lg border border-dashed border-[var(--e-border)] bg-[var(--e-surface)] px-6 py-10 text-center">
      <strong className="text-[15px] font-semibold text-[var(--e-text)]">{title}</strong>
      <p className="max-w-md text-[13px] text-[var(--e-muted)]">{description}</p>
      {action && <div className="mt-2">{action}</div>}
    </div>
  )
}

export function Drawer({
  open,
  title,
  description,
  headerExtra,
  onClose,
  children,
  footer,
  footerLeft,
  width = 'max-w-[540px]',
}: {
  open: boolean
  title: string
  description?: string
  headerExtra?: ReactNode
  onClose: () => void
  children: ReactNode
  footer?: ReactNode
  footerLeft?: ReactNode
  width?: string
}) {
  useEffect(() => {
    if (!open) return
    const prevOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => {
      document.body.style.overflow = prevOverflow
      window.removeEventListener('keydown', onKey)
    }
  }, [open, onClose])

  if (!open) return null

  return (
    <div
      role="dialog"
      aria-modal="true"
      className="fixed inset-0 z-40 flex justify-end bg-black/35"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose()
      }}
    >
      <div
        className={cn(
          'e-drawer-panel flex h-full w-full flex-col border-l border-[var(--e-border)] bg-[var(--e-surface)] text-[var(--e-text)] shadow-[var(--e-shadow-lg)]',
          width,
        )}
      >
        <div className="shrink-0 border-b border-[var(--e-border)] px-6 py-4">
          <div className="flex items-start justify-between gap-4">
            <div className="min-w-0">
              <h3 className="truncate text-[17px] font-semibold leading-snug text-[var(--e-text)]">
                {title}
              </h3>
              {description && (
                <p className="mt-1 text-[13px] text-[var(--e-muted)]">{description}</p>
              )}
            </div>
            <button
              type="button"
              aria-label="关闭侧边抽屉"
              onClick={onClose}
              className="flex h-8 w-8 shrink-0 items-center justify-center rounded-md text-[var(--e-muted)] transition-colors hover:bg-[var(--e-subtle)] hover:text-[var(--e-text)]"
            >
              <IconX size={16} />
            </button>
          </div>
          {headerExtra && <div className="mt-3">{headerExtra}</div>}
        </div>

        <div className="flex-1 overflow-y-auto px-6 py-5">{children}</div>

        {(footer || footerLeft) && (
          <div className="flex shrink-0 items-center justify-between gap-3 border-t border-[var(--e-border)] bg-[var(--e-surface)] px-6 py-3.5">
            <div className="flex items-center gap-2">{footerLeft}</div>
            <div className="flex items-center gap-2">{footer}</div>
          </div>
        )}
      </div>
    </div>
  )
}

export function Dialog({
  open,
  title,
  description,
  onClose,
  children,
  footer,
  maxWidth = 'max-w-lg',
}: {
  open: boolean
  title: string
  description?: string
  onClose: () => void
  children: ReactNode
  footer?: ReactNode
  maxWidth?: string
}) {
  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [open, onClose])

  if (!open) return null

  return (
    <div
      role="dialog"
      aria-modal="true"
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/45 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose()
      }}
    >
      <div
        className={cn(
          'w-full rounded-xl border border-[var(--e-border)] bg-[var(--e-surface)] p-5 shadow-[var(--e-shadow-lg)]',
          maxWidth,
        )}
      >
        <div className="flex items-start justify-between gap-4">
          <div>
            <h3 className="text-[16px] font-semibold text-[var(--e-text)]">{title}</h3>
            {description && (
              <p className="mt-1 text-[13px] text-[var(--e-muted)]">{description}</p>
            )}
          </div>
          <button
            type="button"
            aria-label="关闭弹窗"
            onClick={onClose}
            className="flex h-8 w-8 items-center justify-center rounded-md text-[var(--e-muted)] transition-colors hover:bg-[var(--e-subtle)] hover:text-[var(--e-text)]"
          >
            <IconX size={16} />
          </button>
        </div>
        <div className="mt-4">{children}</div>
        {footer && <div className="mt-5 flex justify-end gap-2">{footer}</div>}
      </div>
    </div>
  )
}

export function Toast({ message, onClose }: { message: string; onClose: () => void }) {
  useEffect(() => {
    if (!message) return
    const t = setTimeout(onClose, 2600)
    return () => clearTimeout(t)
  }, [message, onClose])

  if (!message) return null
  return (
    <div
      role="status"
      className="fixed bottom-5 right-5 z-50 inline-flex items-center gap-2.5 rounded-lg border border-[var(--e-border)] bg-[var(--e-surface)] px-4 py-2.5 text-[14px] text-[var(--e-text)] shadow-[var(--e-shadow-md)]"
    >
      <span className="h-2 w-2 rounded-full bg-[var(--e-success)]" />
      <span>{message}</span>
    </div>
  )
}
