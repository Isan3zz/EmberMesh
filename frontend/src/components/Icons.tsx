import type { SVGProps } from 'react'

type IconProps = SVGProps<SVGSVGElement> & {
  size?: number
}

function baseProps(size: number, props: IconProps): SVGProps<SVGSVGElement> {
  const { size: _s, ...rest } = props
  return {
    width: size,
    height: size,
    viewBox: '0 0 24 24',
    fill: 'none',
    stroke: 'currentColor',
    strokeWidth: 1.65,
    strokeLinecap: 'round',
    strokeLinejoin: 'round',
    ...rest,
  }
}

export function IconTerminal({ size = 14, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <polyline points="4 17 10 11 4 5" />
      <line x1="12" y1="19" x2="20" y2="19" />
    </svg>
  )
}

export function IconCoffee({ size = 14, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <path d="M17 8h1a4 4 0 1 1 0 8h-1" />
      <path d="M3 8h14v8a4 4 0 0 1-4 4H7a4 4 0 0 1-4-4Z" />
      <line x1="6" y1="2" x2="6" y2="4" />
      <line x1="10" y1="2" x2="10" y2="4" />
      <line x1="14" y1="2" x2="14" y2="4" />
    </svg>
  )
}

export function IconKey({ size = 14, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <circle cx="7.5" cy="15.5" r="5.5" />
      <path d="m21 2-9.6 9.6" />
      <path d="m15.5 7.5 3 3L22 7l-3-3" />
    </svg>
  )
}

export function IconSliders({ size = 14, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <line x1="4" y1="21" x2="4" y2="14" />
      <line x1="4" y1="10" x2="4" y2="3" />
      <line x1="12" y1="21" x2="12" y2="12" />
      <line x1="12" y1="8" x2="12" y2="3" />
      <line x1="20" y1="21" x2="20" y2="16" />
      <line x1="20" y1="12" x2="20" y2="3" />
      <line x1="2" y1="14" x2="6" y2="14" />
      <line x1="10" y1="8" x2="14" y2="8" />
      <line x1="18" y1="16" x2="22" y2="16" />
    </svg>
  )
}

export function IconPip({ size = 14, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <rect x="2" y="4" width="20" height="16" rx="2.5" />
      <rect x="12" y="11" width="7" height="6" rx="1.2" />
    </svg>
  )
}

export function IconExpand({ size = 14, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <polyline points="15 3 21 3 21 9" />
      <polyline points="9 21 3 21 3 15" />
      <line x1="21" y1="3" x2="14" y2="10" />
      <line x1="3" y1="21" x2="10" y2="14" />
    </svg>
  )
}

export function IconPin({ size = 14, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <line x1="12" y1="17" x2="12" y2="22" />
      <path d="M5 17h14v-1.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V6h1a2 2 0 0 0 0-4H8a2 2 0 0 0 0 4h1v4.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24Z" />
    </svg>
  )
}

export function IconMinus({ size = 14, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <line x1="5" y1="12" x2="19" y2="12" />
    </svg>
  )
}

export function IconClose({ size = 14, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <line x1="18" y1="6" x2="6" y2="18" />
      <line x1="6" y1="6" x2="18" y2="18" />
    </svg>
  )
}

export function IconCopy({ size = 13, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <rect x="9" y="9" width="13" height="13" rx="2" />
      <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
    </svg>
  )
}

export function IconCheck({ size = 13, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <polyline points="20 6 9 17 4 12" />
    </svg>
  )
}

export function IconRefresh({ size = 13, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <path d="M21 12a9 9 0 1 1-2.64-6.36" />
      <polyline points="21 3 21 9 15 9" />
    </svg>
  )
}

export function IconChevronDown({ size = 13, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <polyline points="6 9 12 15 18 9" />
    </svg>
  )
}

export function IconChevronLeft({ size = 14, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <polyline points="15 18 9 12 15 6" />
    </svg>
  )
}

export function IconArrowRight({ size = 12, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <line x1="5" y1="12" x2="19" y2="12" />
      <polyline points="12 5 19 12 12 19" />
    </svg>
  )
}

export function IconNetwork({ size = 15, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <circle cx="12" cy="5" r="2.5" />
      <circle cx="5" cy="19" r="2.5" />
      <circle cx="19" cy="19" r="2.5" />
      <line x1="10.8" y1="7.2" x2="6.2" y2="16.8" />
      <line x1="13.2" y1="7.2" x2="17.8" y2="16.8" />
      <line x1="7.5" y1="19" x2="16.5" y2="19" />
    </svg>
  )
}

export function IconLaptop({ size = 14, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <rect x="3" y="4" width="18" height="12" rx="2" />
      <line x1="2" y1="20" x2="22" y2="20" />
    </svg>
  )
}

export function IconServer({ size = 14, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <rect x="3" y="3" width="18" height="7" rx="1.8" />
      <rect x="3" y="14" width="18" height="7" rx="1.8" />
      <line x1="7" y1="6.5" x2="7.01" y2="6.5" />
      <line x1="7" y1="17.5" x2="7.01" y2="17.5" />
    </svg>
  )
}

export function IconUsers({ size = 14, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2" />
      <circle cx="9" cy="7" r="4" />
      <path d="M22 21v-2a4 4 0 0 0-3-3.87" />
      <path d="M16 3.13a4 4 0 0 1 0 7.75" />
    </svg>
  )
}

export function IconShield({ size = 13, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" />
    </svg>
  )
}

export function IconLock({ size = 12, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <rect x="4" y="11" width="16" height="10" rx="2" />
      <path d="M8 11V7a4 4 0 0 1 8 0v4" />
    </svg>
  )
}

export function IconBrandMark({ size = 16, ...props }: IconProps) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none" {...props}>
      <defs>
        <linearGradient id="emBrandSilver" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stopColor="#ECEEF2" />
          <stop offset="100%" stopColor="#CFD4DC" />
        </linearGradient>
        <linearGradient id="emBrandFlame" x1="0.2" y1="0" x2="0.5" y2="1">
          <stop offset="0%" stopColor="#FFB11B" />
          <stop offset="52%" stopColor="#FF7A18" />
          <stop offset="100%" stopColor="#F44316" />
        </linearGradient>
      </defs>
      <path
        d="M7.68 9.05 C8.32 8.33 9.02 7.65 9.62 6.90 C9.87 6.59 10.11 6.26 10.32 5.92 C10.46 5.70 10.58 5.48 10.69 5.24 C10.82 4.97 10.94 4.68 11.03 4.39 C11.10 4.15 11.17 3.91 11.19 3.66 C11.26 3.03 11.20 2.39 11.20 1.76 C11.60 2.16 12.05 2.52 12.39 2.97 C12.65 3.31 12.86 3.68 13.04 4.07 C13.15 4.31 13.24 4.57 13.30 4.83 C13.36 5.07 13.41 5.30 13.42 5.54 C13.44 5.95 13.40 6.37 13.32 6.77 C13.27 7.04 13.19 7.31 13.08 7.56 C12.93 7.93 12.75 8.29 12.54 8.62 C12.36 8.92 12.15 9.19 11.94 9.46 C11.56 9.92 11.14 10.34 10.74 10.79 L11.54 11.77 L9.96 13.28 L9.14 12.44 C8.78 12.89 8.37 13.32 8.06 13.81 C7.92 14.04 7.80 14.29 7.70 14.55 C7.60 14.82 7.52 15.09 7.47 15.37 C7.43 15.63 7.41 15.89 7.42 16.15 C7.43 16.37 7.46 16.60 7.52 16.82 C7.62 17.21 7.75 17.59 7.94 17.94 C8.08 18.21 8.27 18.46 8.48 18.68 C8.69 18.91 8.92 19.12 9.17 19.30 C9.55 19.57 9.99 19.76 10.40 19.99 C10.67 19.79 10.95 19.60 11.20 19.38 C11.44 19.18 11.65 18.96 11.86 18.73 C12.02 18.54 12.18 18.34 12.31 18.13 C12.42 17.96 12.52 17.77 12.59 17.58 C12.65 17.41 12.69 17.22 12.71 17.04 C12.73 16.84 12.72 16.64 12.68 16.45 C12.62 16.16 12.47 15.90 12.37 15.62 L13.95 14.18 C14.08 14.34 14.23 14.50 14.34 14.68 C14.50 14.95 14.64 15.25 14.75 15.55 C14.83 15.80 14.90 16.07 14.93 16.33 C14.96 16.59 14.98 16.85 14.95 17.11 C14.91 17.52 14.80 17.93 14.66 18.33 C14.59 18.54 14.49 18.74 14.37 18.93 C14.22 19.19 14.05 19.44 13.86 19.68 C13.46 20.17 13.01 20.61 12.54 21.04 C12.07 21.48 11.55 21.85 11.06 22.26 C10.73 22.20 10.40 22.17 10.08 22.10 C9.75 22.02 9.42 21.92 9.11 21.79 C8.69 21.62 8.29 21.41 7.91 21.18 C7.62 21.00 7.35 20.79 7.09 20.57 C6.86 20.38 6.64 20.17 6.44 19.94 C6.14 19.60 5.86 19.24 5.62 18.86 C5.45 18.60 5.29 18.32 5.17 18.03 C5.01 17.68 4.88 17.32 4.79 16.94 C4.70 16.59 4.64 16.23 4.60 15.87 C4.57 15.55 4.56 15.23 4.58 14.91 C4.60 14.52 4.66 14.13 4.74 13.75 C4.80 13.47 4.88 13.21 4.98 12.95 C5.11 12.58 5.28 12.22 5.46 11.88 C5.61 11.61 5.77 11.36 5.94 11.12 C6.16 10.80 6.39 10.50 6.64 10.21 C6.97 9.81 7.33 9.44 7.68 9.05 Z"
        fill="url(#emBrandSilver)"
      />
      <path
        d="M13.11 22.23 C13.06 22.24 13.00 22.25 12.94 22.26 L12.50 21.83 C12.97 21.39 13.48 20.99 13.91 20.51 C14.26 20.13 14.50 19.67 14.84 19.29 C15.09 19.01 15.41 18.81 15.65 18.53 C15.87 18.26 16.06 17.97 16.21 17.65 C16.36 17.33 16.46 16.99 16.53 16.65 C16.61 16.27 16.64 15.89 16.63 15.50 C16.61 15.10 16.53 14.69 16.44 14.29 C16.36 13.95 16.25 13.60 16.11 13.28 C15.89 12.77 15.60 12.30 15.34 11.82 C15.31 11.82 15.26 11.82 15.23 11.84 C14.84 12.08 14.68 12.57 14.37 12.90 C13.68 13.66 12.84 14.28 12.14 15.03 C11.98 15.21 11.81 15.39 11.68 15.60 C11.55 15.80 11.45 16.02 11.37 16.25 C11.32 16.41 11.28 16.57 11.27 16.74 C11.26 16.95 11.28 17.15 11.32 17.35 C11.38 17.62 11.51 17.86 11.61 18.12 C11.35 18.38 11.11 18.67 10.84 18.92 C10.62 19.13 10.43 19.41 10.14 19.51 C10.11 19.53 10.07 19.51 10.03 19.51 C9.91 19.34 9.78 19.18 9.67 19.00 C9.49 18.68 9.33 18.34 9.21 17.99 C9.13 17.71 9.07 17.42 9.05 17.13 C9.02 16.84 9.03 16.55 9.07 16.26 C9.13 15.87 9.24 15.49 9.40 15.13 C9.56 14.76 9.79 14.42 10.03 14.10 C10.24 13.82 10.49 13.56 10.74 13.30 C11.46 12.55 12.30 11.92 13.00 11.15 C13.39 10.72 13.75 10.27 14.06 9.78 C14.24 9.49 14.38 9.19 14.51 8.87 C14.60 8.65 14.68 8.41 14.74 8.17 C14.83 7.86 14.89 7.55 14.93 7.23 C14.98 6.85 14.98 6.46 15.00 6.07 C15.40 6.51 15.82 6.93 16.20 7.39 C16.53 7.80 16.84 8.24 17.13 8.68 C17.44 9.15 17.73 9.64 17.99 10.13 C18.16 10.44 18.31 10.76 18.44 11.08 C18.63 11.52 18.81 11.96 18.95 12.42 C19.07 12.77 19.16 13.13 19.23 13.49 C19.33 13.99 19.40 14.49 19.42 15.00 C19.43 15.34 19.42 15.69 19.37 16.03 C19.32 16.48 19.23 16.92 19.09 17.35 C18.98 17.71 18.83 18.06 18.65 18.40 C18.43 18.81 18.18 19.20 17.89 19.56 C17.69 19.82 17.46 20.06 17.22 20.29 C16.96 20.53 16.68 20.76 16.39 20.97 C16.05 21.21 15.69 21.42 15.32 21.60 C14.95 21.77 14.56 21.91 14.17 22.02 C13.82 22.12 13.47 22.16 13.11 22.23 Z"
        fill="url(#emBrandFlame)"
      />
    </svg>
  )
}

export function IconBolt({ size = 12, ...props }: IconProps) {
  return (
    <svg {...baseProps(size, props)}>
      <polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2" />
    </svg>
  )
}
