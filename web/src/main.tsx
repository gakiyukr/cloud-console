import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { BrowserRouter, Navigate, Route, Routes } from 'react-router-dom'
import { ToastProvider } from './components/toast-provider'
import { ConsoleLayout } from './ConsoleLayout'
import AuthErrorPage from './pages/AuthError'
import DashboardPage from './pages/Dashboard'
import LogoutPage from './pages/Logout'
import EmergencyPage from './pages/Emergency'
import Ec2Page from './pages/Ec2'
import LightsailPage from './pages/Lightsail'
import InstancesPage from './pages/Instances'
import AliyunPage from './pages/Aliyun'
import SharePage from './pages/Share'
import ShareViewPage from './pages/ShareView'
import SecurityGroupsPage from './pages/SecurityGroups'
import NetworkPage from './pages/Network'
import ReservedIPsPage from './pages/ReservedIPs'
import ObservabilityPage from './pages/Observability'
import TenantPage from './pages/Tenant'
import DDnsPage from './pages/DDns'
import SettingsPage from './pages/Settings'
import Ec2NewPage from './pages/Ec2New'
import LightsailNewPage from './pages/LightsailNew'
import InstancesNewPage from './pages/InstancesNew'
import WavelengthPage from './pages/Wavelength'
import Ec2NewWavelengthPage from './pages/Ec2NewWavelength'
import ExportPage from './pages/Export'
import SetupPage from './pages/Setup'
import Status401 from './pages/Status401'
import Status403 from './pages/Status403'
import Status404 from './pages/Status404'
import Status500 from './pages/Status500'
import Status503 from './pages/Status503'
import AccountsPage from './pages/Accounts'
import LogsPage from './pages/Logs'
import './styles.css'

function NotFound() {
  return (
    <div className="grid min-h-dvh place-items-center">
      <div className="text-center">
        <p className="text-sm text-default-500">404</p>
        <h1 className="mt-2 text-xl font-semibold">頁面不存在</h1>
        <a className="mt-4 inline-block text-sm underline" href="/ec2">返回 EC2</a>
      </div>
    </div>
  )
}

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <ToastProvider />
    <BrowserRouter>
      <Routes>
        <Route path="/login" element={<Navigate to="/auth-error" replace />} />
        <Route path="/auth-error" element={<AuthErrorPage />} />
        <Route path="/logout" element={<LogoutPage />} />
        <Route path="/emergency" element={<EmergencyPage />} />
        <Route path="/share/:token" element={<ShareViewPage />} />
        <Route element={<ConsoleLayout />}>
          <Route path="/" element={<DashboardPage />} />
          <Route path="/ec2" element={<Ec2Page />} />
          <Route path="/ec2/new" element={<Ec2NewPage />} />
          <Route path="/settings" element={<SettingsPage />} />
          <Route path="/lightsail" element={<LightsailPage />} />
          <Route path="/lightsail/new" element={<LightsailNewPage />} />
          <Route path="/wavelength" element={<WavelengthPage />} />
          <Route path="/ec2/new/wavelength" element={<Ec2NewWavelengthPage />} />
          <Route path="/export" element={<ExportPage />} />
          <Route path="/security-groups" element={<SecurityGroupsPage />} />
          <Route path="/instances" element={<InstancesPage />} />
          <Route path="/instances/new" element={<InstancesNewPage />} />
          <Route path="/network" element={<NetworkPage />} />
          <Route path="/reserved-ips" element={<ReservedIPsPage />} />
          <Route path="/observability" element={<ObservabilityPage />} />
          <Route path="/tenant" element={<TenantPage />} />
          <Route path="/aliyun" element={<AliyunPage />} />
          <Route path="/accounts" element={<AccountsPage />} />
          <Route path="/logs" element={<LogsPage />} />
          <Route path="/share" element={<SharePage />} />
          <Route path="/ddns" element={<DDnsPage />} />
        </Route>
        <Route path="/setup" element={<SetupPage />} />
        <Route path="/401" element={<Status401 />} />
        <Route path="/403" element={<Status403 />} />
        <Route path="/404" element={<Status404 />} />
        <Route path="/500" element={<Status500 />} />
        <Route path="/503" element={<Status503 />} />
        <Route path="*" element={<Status404 />} />
      </Routes>
    </BrowserRouter>
  </StrictMode>,
)
