import { StrictMode, useMemo } from 'react'
import { createRoot } from 'react-dom/client'
import { BrowserRouter, Navigate, Route, Routes, useLocation } from 'react-router-dom'
import { ToastProvider } from './components/toast-provider'
import { ConsoleLayout } from './ConsoleLayout'
import AuthErrorPage from './pages/AuthError'
import DashboardPage from './pages/Dashboard'
import LogoutPage from './pages/Logout'
import EmergencyPage from './pages/Emergency'
import Ec2Page from './pages/Ec2'
import LightsailPage from './pages/Lightsail'
import InstancesPage from './pages/Instances'
import AliyunEcsPage from './pages/AliyunEcs'
import { AliyunFeaturePage } from './pages/AliyunFeature'
import { AliyunAccountHealth } from './components/aliyun-account-health'
import { AliyunAuditPanel } from './components/aliyun-audit-panel'
import { AliyunEcsCreate } from './components/aliyun-ecs-create'
import { AliyunEcsResources } from './components/aliyun-ecs-resources'
import { AliyunSwasPanel } from './components/aliyun-swas-panel'
import { AliyunNetworkPanel } from './components/aliyun-network-panel'
import { AliyunOrchestrationPanel } from './components/aliyun-orchestration-panel'
import SharePage from './pages/Share'
import ShareViewPage from './pages/ShareView'
import SecurityGroupsPage from './pages/SecurityGroups'
import AwsCliPage from './pages/AwsCli'
import NetworkPage from './pages/Network'
import ReservedIPsPage from './pages/ReservedIPs'
import ObservabilityPage from './pages/Observability'
import TenantPage from './pages/Tenant'
import DDnsPage from './pages/DDns'
import SettingsPage from './pages/Settings'
import SystemPage from './pages/System'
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
import { ErrorBoundary } from './components/error-boundary'
import { ConfirmProvider } from './components/confirm-provider'

function NotFound() {
  return (
    <div className="grid min-h-dvh place-items-center">
      <div className="text-center">
        <p className="text-sm text-default-500">404</p>
        <h1 className="mt-2 text-xl font-semibold">頁面不存在</h1>
        <a className="mt-4 inline-block text-sm underline" href="/aws/ec2">返回 EC2</a>
      </div>
    </div>
  )
}

function LegacyRedirect({ to }: { to: string }) {
  const location = useLocation()
  const target = useMemo(() => {
    // 舊版 hash 路由（如 /#/ec2/new）轉為新版路徑，保留 query。
    const hash = location.hash.startsWith('#/') ? location.hash.slice(1) : ''
    const base = hash ? hash.split(/[?#]/)[0] : to
    return { pathname: base, search: location.search }
  }, [location.hash, location.search, to])
  return <Navigate to={target} replace />
}

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <ToastProvider />
    <ErrorBoundary>
      <ConfirmProvider>
      <BrowserRouter>
      <Routes>
        <Route path="/login" element={<Navigate to="/auth-error" replace />} />
        <Route path="/auth-error" element={<AuthErrorPage />} />
        <Route path="/logout" element={<LogoutPage />} />
        <Route path="/emergency" element={<EmergencyPage />} />
        <Route path="/share/:token" element={<ShareViewPage />} />
        <Route element={<ConsoleLayout />}>
          <Route path="/" element={<DashboardPage />} />
          <Route path="/aws/ec2" element={<Ec2Page />} />
          <Route path="/aws/ec2/new" element={<Ec2NewPage />} />
          <Route path="/aws/ec2/new/wavelength" element={<Ec2NewWavelengthPage />} />
          <Route path="/aws/lightsail" element={<LightsailPage />} />
          <Route path="/aws/lightsail/new" element={<LightsailNewPage />} />
          <Route path="/aws/security-groups" element={<SecurityGroupsPage />} />
          <Route path="/aws/cli" element={<AwsCliPage />} />
          <Route path="/aws/wavelength" element={<WavelengthPage />} />
          <Route path="/oci/instances" element={<InstancesPage />} />
          <Route path="/oci/instances/new" element={<InstancesNewPage />} />
          <Route path="/oci/network" element={<NetworkPage />} />
          <Route path="/oci/reserved-ips" element={<ReservedIPsPage />} />
          <Route path="/oci/observability" element={<ObservabilityPage />} />
          <Route path="/oci/tenant" element={<TenantPage />} />
          <Route path="/aliyun/ecs" element={<AliyunEcsPage />} />
          <Route path="/aliyun/ecs/guard" element={<AliyunEcsPage />} />
          <Route path="/aliyun/guard" element={<LegacyRedirect to="/aliyun/ecs/guard" />} />
          <Route path="/aliyun/health" element={
            <AliyunFeaturePage title="阿里雲帳號與費用" description="餘額、代金券、資源包與帳單概覽">
              {id => <AliyunAccountHealth accountId={id} />}
            </AliyunFeaturePage>
          } />
          <Route path="/aliyun/audit" element={
            <AliyunFeaturePage title="隱形扣費體檢" description="跨地域掃描閒置 EIP／雲碟／快照、停機模式與流量違規風險">
              {id => <AliyunAuditPanel accountId={id} />}
            </AliyunFeaturePage>
          } />
          <Route path="/aliyun/ecs/create" element={
            <AliyunFeaturePage title="ECS 建機" description="分段選項、價格試算與 SSE 部署">
              {id => <AliyunEcsCreate accountId={id} />}
            </AliyunFeaturePage>
          } />
          <Route path="/aliyun/ecs/resources" element={
            <AliyunFeaturePage title="ECS 資源" description="SSH 金鑰對、自訂映像、雲碟與快照">
              {id => <AliyunEcsResources accountId={id} />}
            </AliyunFeaturePage>
          } />
          <Route path="/aliyun/swas" element={
            <AliyunFeaturePage title="SWAS 輕量應用伺服器" description="實例、流量包、電源與防火牆">
              {id => <AliyunSwasPanel accountId={id} />}
            </AliyunFeaturePage>
          } />
          <Route path="/aliyun/network" element={
            <AliyunFeaturePage title="阿里雲網路資源" description="EIP 無損更換、共享頻寬包、安全群組與 VPC／vSwitch">
              {id => <AliyunNetworkPanel accountId={id} />}
            </AliyunFeaturePage>
          } />
          <Route path="/aliyun/orchestration" element={
            <AliyunFeaturePage title="阿里雲編排與整合" description="多機輪換、預算接力、探活、DNS、通知與 RAM 審計">
              {id => <AliyunOrchestrationPanel accountId={id} />}
            </AliyunFeaturePage>
          } />
          <Route path="/settings" element={<SettingsPage />} />
          <Route path="/system" element={<SystemPage />} />
          <Route path="/export" element={<ExportPage />} />
          <Route path="/ec2" element={<LegacyRedirect to="/aws/ec2" />} />
          <Route path="/ec2/new" element={<LegacyRedirect to="/aws/ec2/new" />} />
          <Route path="/ec2/new/wavelength" element={<LegacyRedirect to="/aws/ec2/new/wavelength" />} />
          <Route path="/lightsail" element={<LegacyRedirect to="/aws/lightsail" />} />
          <Route path="/lightsail/new" element={<LegacyRedirect to="/aws/lightsail/new" />} />
          <Route path="/security-groups" element={<LegacyRedirect to="/aws/security-groups" />} />
          <Route path="/wavelength" element={<LegacyRedirect to="/aws/ec2/new/wavelength" />} />
          <Route path="/instances" element={<LegacyRedirect to="/oci/instances" />} />
          <Route path="/instances/new" element={<LegacyRedirect to="/oci/instances/new" />} />
          <Route path="/network" element={<LegacyRedirect to="/oci/network" />} />
          <Route path="/reserved-ips" element={<LegacyRedirect to="/oci/reserved-ips" />} />
          <Route path="/observability" element={<LegacyRedirect to="/oci/observability" />} />
          <Route path="/tenant" element={<LegacyRedirect to="/oci/tenant" />} />
          <Route path="/aliyun" element={<LegacyRedirect to="/aliyun/ecs" />} />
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
      </ConfirmProvider>
    </ErrorBoundary>
  </StrictMode>,
)
