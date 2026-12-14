import {useEffect, useState} from 'react';
import {Navigate, Route, Routes, useLocation} from 'react-router-dom';
import {AppShell} from '@astryxdesign/core/AppShell';
import {SideNav, SideNavHeading, SideNavItem, SideNavSection} from '@astryxdesign/core/SideNav';
import {Button} from '@astryxdesign/core/Button';
import {getToken, setToken, setUnauthorizedHandler} from './api';
import {LoginPage} from './pages/Login';
import {DashboardPage} from './pages/Dashboard';
import {AgentsPage} from './pages/Agents';
import {ModelsPage} from './pages/Models';
import {MCPPage} from './pages/MCP';
import {KagglePage} from './pages/Kaggle';
import {SSHSpeechPage} from './pages/SSHSpeech';
import {MonitorPage} from './pages/Monitor';
import {DevicesPage} from './pages/Devices';
import {HistoryPage} from './pages/History';
import {PlaygroundPage} from './pages/Playground';
import {UsersPage} from './pages/Users';
import {TalkApp} from './pages/Talk';
import {
  AgentIcon,
  DashboardIcon,
  DeviceIcon,
  HistoryIcon,
  LogoMark,
  ModelIcon,
  PlayIcon,
  PlugIcon,
  PulseIcon,
  ServerIcon,
  UsersIcon,
  WaveIcon,
} from './navIcons';

const WORKSPACE = [
  {href: '/', label: '概览', icon: DashboardIcon},
  {href: '/agents', label: '智能体', icon: AgentIcon},
  {href: '/models', label: '模型配置', icon: ModelIcon},
  {href: '/mcp', label: 'MCP 服务', icon: PlugIcon},
  {href: '/kaggle', label: 'Kaggle 语音', icon: WaveIcon},
  {href: '/ssh-speech', label: '自有服务器语音', icon: ServerIcon},
  {href: '/monitor', label: '服务器监控', icon: PulseIcon},
] as const;

const OPERATIONS = [
  {href: '/devices', label: '设备管理', icon: DeviceIcon},
  {href: '/users', label: '用户管理', icon: UsersIcon},
  {href: '/history', label: '聊天记录', icon: HistoryIcon},
  {href: '/playground', label: '在线测试', icon: PlayIcon},
] as const;

export function App() {
  // The phone talk page is for app users and has its own login.
  if (useLocation().pathname.startsWith('/talk')) return <TalkApp />;
  return <Console />;
}

function Console() {
  const [authed, setAuthed] = useState(() => !!getToken());
  const location = useLocation();

  useEffect(() => setUnauthorizedHandler(() => setAuthed(false)), []);

  if (!authed) {
    return <LoginPage onLogin={() => setAuthed(true)} />;
  }

  const isSelected = (href: string) =>
    href === '/' ? location.pathname === '/' : location.pathname.startsWith(href);

  const sideNav = (
    <SideNav
      header={<SideNavHeading icon={<LogoMark />} heading="小智 AI" subheading="Go 服务控制台" headingHref="/" />}
      footer={
        <Button
          label="退出登录"
          variant="ghost"
          width="100%"
          onClick={() => {
            setToken(null);
            setAuthed(false);
          }}
        />
      }>
      <SideNavSection title="工作台">
        {WORKSPACE.map(item => (
          <SideNavItem
            key={item.href}
            label={item.label}
            href={item.href}
            icon={item.icon}
            isSelected={isSelected(item.href)}
          />
        ))}
      </SideNavSection>
      <SideNavSection title="运营">
        {OPERATIONS.map(item => (
          <SideNavItem
            key={item.href}
            label={item.label}
            href={item.href}
            icon={item.icon}
            isSelected={isSelected(item.href)}
          />
        ))}
      </SideNavSection>
    </SideNav>
  );

  return (
    <AppShell sideNav={sideNav}>
      <Routes>
        <Route path="/" element={<DashboardPage />} />
        <Route path="/agents" element={<AgentsPage />} />
        <Route path="/models" element={<ModelsPage />} />
        <Route path="/mcp" element={<MCPPage />} />
        <Route path="/kaggle" element={<KagglePage />} />
        <Route path="/ssh-speech" element={<SSHSpeechPage />} />
        <Route path="/monitor" element={<MonitorPage />} />
        <Route path="/devices" element={<DevicesPage />} />
        <Route path="/history" element={<HistoryPage />} />
        <Route path="/users" element={<UsersPage />} />
        <Route path="/playground" element={<PlaygroundPage />} />
        <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
    </AppShell>
  );
}
