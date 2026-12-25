import { Component, type ErrorInfo, type ReactNode } from 'react'

type Props = { children: ReactNode }
type State = { error: Error | null; info: ErrorInfo | null }

export class ErrorBoundary extends Component<Props, State> {
  state: State = { error: null, info: null }

  static getDerivedStateFromError(error: Error): Partial<State> {
    return { error }
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    this.setState({ error, info })
    console.error('Unhandled UI error', error, info)
  }

  render() {
    if (!this.state.error) return this.props.children
    return (
      <div className="grid min-h-dvh place-items-center bg-default-50 p-6">
        <div className="w-full max-w-2xl rounded-xl border border-danger/30 bg-white p-6 shadow-sm dark:bg-zinc-900">
          <h1 className="text-lg font-semibold text-danger">頁面發生錯誤</h1>
          <p className="mt-2 text-sm text-default-600">{this.state.error.message}</p>
          <pre className="mt-3 max-h-64 overflow-auto rounded-lg bg-default-100 p-3 text-xs">
            {this.state.error.stack || ''}
            {this.state.info?.componentStack || ''}
          </pre>
          <button type="button" className="mt-4 rounded-md border px-3 py-1.5 text-sm" onClick={() => window.location.reload()}>
            重新載入
          </button>
        </div>
      </div>
    )
  }
}
