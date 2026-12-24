import { Outlet } from 'react-router-dom'
import { AppShell } from './components/app-shell'
import { ConsoleGuard } from './ConsoleGuard'

export function ConsoleLayout() {
  return (
    <ConsoleGuard>
      <AppShell>
        <Outlet />
      </AppShell>
    </ConsoleGuard>
  )
}
