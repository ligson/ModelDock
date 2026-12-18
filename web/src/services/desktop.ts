export interface WindowRuntime {
  WindowMinimise(): void
  WindowToggleMaximise(): void
  WindowIsMaximised(): Promise<boolean>
  Quit(): void
}

const runtime = (window as Window & { runtime?: WindowRuntime }).runtime
export const windowsDesktop = navigator.userAgent.includes('Windows NT') && runtime?.WindowMinimise
  ? runtime
  : undefined
