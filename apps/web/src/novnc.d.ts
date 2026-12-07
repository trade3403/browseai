// Narrow interface for the pinned noVNC dependency. Do not expose input methods.
declare module '@novnc/novnc' {
  export default class RFB {
    constructor(target: HTMLElement, url: string, options: {shared: boolean; wsProtocols: string[]})
    viewOnly: boolean
    scaleViewport: boolean
    resizeSession: boolean
    focusOnClick: boolean
    disconnect(): void
    addEventListener(type: string, listener: (event: Event) => void): void
  }
}
