import React, { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Link, useLocation } from 'react-router-dom'
import { useAuth } from '../context/AuthContext'
import { useTheme } from '../context/ThemeContext'
import { staticUrl } from '../utils/api'
import ThemeSwitcher from '../components/common/ThemeSwitcher'
import { randomTabAccent, type TabAccent } from '../utils/tabAccent'

const PUBLIC_LINKS = [
  { to: '/', label: '首页' },
  { to: '/problems', label: '题目大厅' },
  { to: '/contests', label: '赛事大厅' },
  { to: '/scoreboard', label: '排行榜' },
]

const MEMBER_LINKS = [
  { to: '/submissions', label: '提交记录' },
  { to: '/team', label: '我的队伍' },
]

const ADMIN_LINK = { to: '/admin', label: '管理面板' }

function getLevelInfo(score: number = 0) {
  if (score < 1000) return { title: '新手', color: 'text-zinc-600', bg: 'bg-zinc-100' }
  if (score < 3000) return { title: '入门', color: 'text-emerald-700', bg: 'bg-emerald-100' }
  if (score < 4500) return { title: '进阶', color: 'text-amber-700', bg: 'bg-amber-100' }
  if (score < 5500) return { title: '熟练', color: 'text-orange-700', bg: 'bg-orange-100' }
  if (score < 6000) return { title: '专家', color: 'text-rose-700', bg: 'bg-rose-100' }
  return { title: '大师', color: 'text-red-700', bg: 'bg-red-100' }
}

function canAccessSiteAdmin(role?: string) {
  return role === 'root' || role === 'site_admin'
}

export default function Header() {
  const { user, isAuthenticated, logout } = useAuth()
  const { theme } = useTheme()
  const location = useLocation()
  const [menuOpen, setMenuOpen] = useState(false)
  const [hoveredLink, setHoveredLink] = useState<string>()
  const [focusedLink, setFocusedLink] = useState<string>()
  const mobileButton = useRef<HTMLButtonElement>(null)
  const mobilePanel = useRef<HTMLElement>(null)
  const desktopNav = useRef<HTMLElement>(null)
  const highlight = useRef<HTMLSpanElement>(null)
  const accent = useRef<TabAccent>()
  const lastTarget = useRef<string>()
  const showAdmin = isAuthenticated && canAccessSiteAdmin(user?.role)
  const desktopLinks = [...PUBLIC_LINKS, ...(isAuthenticated ? MEMBER_LINKS : []), ...(showAdmin ? [ADMIN_LINK] : [])]
  const isActive = (to: string) => location.pathname === to || (to !== '/' && location.pathname.startsWith(`${to}/`))
    || (to === '/contests' && location.pathname.startsWith('/contest/'))
  const activeLink = desktopLinks.find(({ to }) => isActive(to))?.to
  const highlightTarget = hoveredLink ?? focusedLink ?? activeLink

  useLayoutEffect(() => {
    const nav = desktopNav.current
    const indicator = highlight.current
    if (!nav || !indicator) return
    const links = Array.from(nav.querySelectorAll<HTMLAnchorElement>('a[data-nav-link]'))
    const target = links.find((link) => link.dataset.navLink === highlightTarget)
    if (!target) {
      indicator.style.opacity = '0'
      return
    }

    if (highlightTarget !== lastTarget.current) {
      accent.current = randomTabAccent(accent.current)
      indicator.style.backgroundColor = accent.current.bg
      lastTarget.current = highlightTarget
    }

    const position = () => {
      indicator.style.width = `${target.offsetWidth}px`
      indicator.style.height = `${target.offsetHeight}px`
      indicator.style.transform = `translate(${target.offsetLeft}px, ${target.offsetTop}px)`
      indicator.style.opacity = target.offsetWidth ? '1' : '0'
    }
    position()
    const observer = new ResizeObserver(position)
    observer.observe(nav)
    links.forEach((link) => observer.observe(link))
    return () => observer.disconnect()
  }, [highlightTarget, isAuthenticated, showAdmin])

  const handleLogout = () => {
    logout()
    setMenuOpen(false)
  }

  const score = user?.score ?? 0
  const level = getLevelInfo(score)

  const closeMobileMenu = () => {
    setMenuOpen(false)
    mobileButton.current?.focus()
  }

  useLayoutEffect(() => {
    const panel = mobilePanel.current
    if (!panel) return
    panel.inert = !menuOpen
    if (menuOpen) panel.querySelector('button')?.focus()
  }, [menuOpen])

  useEffect(() => {
    if (!menuOpen) {
      document.body.style.overflow = ''
      document.body.style.touchAction = ''
      return
    }

    document.body.style.overflow = 'hidden'
    document.body.style.touchAction = 'none'

    return () => {
      document.body.style.overflow = ''
      document.body.style.touchAction = ''
    }
  }, [menuOpen])

  const renderMobileLink = ({ to, label }: { to: string; label: string }) => {
    return (
      <Link
        key={to}
        to={to}
        aria-current={isActive(to) ? 'page' : undefined}
        onClick={closeMobileMenu}
        className={`block px-3 py-2.5 rounded-lg text-sm font-medium transition-colors ${
          isActive(to)
            ? 'bg-amber-100 text-amber-900 dark:bg-amber-900/35 dark:text-amber-100' 
            : 'text-gray-600 hover:bg-amber-50 hover:text-gray-900 dark:text-gray-300 dark:hover:bg-gray-800 dark:hover:text-gray-100'
        }`}
      >
        {label}
      </Link>
    )
  }

  return (
    <header className="sticky top-0 z-[100] border-b border-amber-100/80 bg-white/88 backdrop-blur-xl dark:border-gray-700/80 dark:bg-gray-900/90">
      <div className="max-w-7xl mx-auto px-4">
        <div className="flex justify-between h-16">
          {/* Logo & Desktop Nav */}
          <div className="flex">
            <Link to="/" className="flex flex-shrink-0 items-center gap-2 mr-8 no-underline">
              <img
                src={theme === 'dark' ? '/favicon-dark.svg' : '/favicon-light.svg'}
                alt=""
                width={32}
                height={32}
                className="h-8 w-8 shrink-0 rounded-lg object-contain"
                aria-hidden={true}
              />
              <h1 className="text-xl font-bold text-slate-900 dark:text-gray-100 tracking-tight">
                CTF Platform
              </h1>
            </Link>
            <nav
              ref={desktopNav}
              className="header-desktop-nav relative isolate"
              aria-label="主导航"
              onPointerLeave={() => setHoveredLink(undefined)}
              onBlur={(event) => {
                if (!event.currentTarget.contains(event.relatedTarget)) setFocusedLink(undefined)
              }}
            >
              <span ref={highlight} className="header-nav-highlight" aria-hidden="true" />
              {desktopLinks.map(({ to, label }) => (
                <Link
                  key={to}
                  to={to}
                  data-nav-link={to}
                  aria-current={activeLink === to ? 'page' : undefined}
                  onPointerEnter={(event) => {
                    if (event.pointerType !== 'touch') setHoveredLink(to)
                  }}
                  onFocus={() => setFocusedLink(to)}
                  className={`relative whitespace-nowrap rounded-lg px-3 py-2.5 text-sm font-medium transition-colors hover:text-slate-950 focus-visible:outline focus-visible:outline-2 focus-visible:outline-amber-500 dark:hover:text-white ${
                    activeLink === to ? 'text-slate-950 dark:text-white' : 'text-gray-600 dark:text-gray-300'
                  }`}
                >
                  {label}
                </Link>
              ))}
            </nav>
          </div>

          {/* User & Actions */}
          <div className="flex items-center gap-4">
            {isAuthenticated && user ? (
              <div className="relative flex items-center gap-4">
                <div className="header-desktop-meta flex-col items-end">
                  <span className="text-sm font-semibold text-gray-700 dark:text-gray-200">{user.display_name}</span>
                  <div className="flex items-center gap-1.5 mt-0.5">
                    <span className={`text-[10px] px-1.5 py-0.5 rounded-full font-bold ${level.bg} ${level.color}`}>
                      {level.title}
                    </span>
                    <span className="text-xs text-gray-500 dark:text-gray-400 font-medium">{score} 分</span>
                  </div>
                </div>
                
                {/* Profile menu dropdown (simplified) */}
                <div className="relative flex items-center">
                  <Link to="/profile" className="flex items-center gap-2 hover:opacity-80 transition focus:outline-none">
                    {user.avatar_url ? (
                      <img
                        src={staticUrl(user.avatar_url)}
                        alt={user.username}
                        className="w-9 h-9 rounded-full object-cover border border-gray-200 dark:border-gray-600 shadow-sm"
                      />
                    ) : (
                      <div className="w-9 h-9 rounded-full bg-gradient-to-tr from-pink-300 to-rose-300 text-white flex items-center justify-center text-sm font-bold shadow-sm">
                        {(user.display_name?.[0] || user.username?.[0] || '?').toUpperCase()}
                      </div>
                    )}
                  </Link>
                </div>
                
                <button
                  onClick={handleLogout}
                  className="header-desktop-logout text-sm text-gray-500 hover:text-red-600 dark:text-gray-400 dark:hover:text-red-400 transition-colors ml-2"
                  title="退出登录"
                >
                  <svg className="w-5 h-5" fill="none" stroke="currentColor" viewBox="0 0 24 24">
                     <path strokeLinecap="round" strokeLinejoin="round" strokeWidth={2} d="M17 16l4-4m0 0l-4-4m4 4H7m6 4v1a3 3 0 01-3 3H6a3 3 0 01-3-3V7a3 3 0 013-3h4a3 3 0 013 3v1" />
                  </svg>
                </button>
                <div className="ml-1 flex items-center">
                  <ThemeSwitcher />
                </div>
              </div>
            ) : (
              <div className="flex items-center gap-3">
                <Link
                  to="/login"
                  className="text-sm font-medium text-gray-700 hover:text-amber-700 dark:text-gray-200 dark:hover:text-amber-400 transition-colors"
                >
                  登录
                </Link>
                <Link
                  to="/register"
                  className="btn-primary text-sm"
                >
                  注册
                </Link>
                <div className="ml-1 flex items-center border-l border-amber-100 pl-3 dark:border-gray-700">
                  <ThemeSwitcher />
                </div>
              </div>
            )}
            
            {/* Mobile menu button */}
            <div className="header-mobile-menu items-center">
              <button
                ref={mobileButton}
                onClick={() => setMenuOpen(!menuOpen)}
                type="button"
                aria-label="打开导航菜单"
                aria-expanded={menuOpen}
                aria-controls="mobile-navigation"
                className="text-gray-500 hover:text-gray-700 dark:text-gray-400 dark:hover:text-gray-200 focus-visible:outline focus-visible:outline-2 focus-visible:outline-amber-500 rounded-md p-2"
              >
                <svg className="w-6 h-6" fill="none" viewBox="0 0 24 24" stroke="currentColor">
                  <path strokeLinecap="round" strokeLinejoin="round" strokeWidth={2} d="M4 6h16M4 12h16M4 18h16" />
                </svg>
              </button>
            </div>
          </div>
        </div>
      </div>

      {/* Mobile nav Drawer */}
      {/* Overlay */}
      <div 
        className={`mobile-backdrop header-mobile-only transition-opacity ${menuOpen ? 'opacity-100' : 'opacity-0 pointer-events-none'}`}
        onClick={closeMobileMenu}
        aria-hidden="true"
      />
      
      {/* Side Panel */}
      <aside ref={mobilePanel} id="mobile-navigation" className={`mobile-panel header-mobile-only ${menuOpen ? 'translate-x-0 opacity-100' : 'translate-x-[110%] opacity-0 pointer-events-none'}`} aria-hidden={!menuOpen} onKeyDown={(event) => {
        if (event.key === 'Escape') closeMobileMenu()
      }}>
        <div className="flex items-center justify-between px-5 h-14 border-b border-amber-100/80 dark:border-gray-700/80">
          <span className="font-bold text-gray-800 dark:text-gray-100 tracking-wide text-base">菜单</span>
          <button onClick={closeMobileMenu} className="p-2 -mr-2 text-gray-400 hover:text-gray-600 hover:bg-white/80 dark:hover:bg-gray-800/80 rounded-full transition-colors" aria-label="关闭菜单">
            <svg className="w-5 h-5" fill="none" viewBox="0 0 24 24" stroke="currentColor">
              <path strokeLinecap="round" strokeLinejoin="round" strokeWidth={2} d="M6 18L18 6M6 6l12 12" />
            </svg>
          </button>
        </div>

        <div className="px-4 py-4 space-y-4 overflow-y-auto flex-1 overscroll-contain">
          {isAuthenticated && user && (
            <div className="soft-card px-3 py-2.5 flex items-center gap-3">
              {user.avatar_url ? (
                <img
                  src={staticUrl(user.avatar_url)}
                  alt={user.username}
                  className="w-10 h-10 rounded-full object-cover border border-gray-200 dark:border-gray-600"
                />
              ) : (
                <div className="w-10 h-10 rounded-full bg-amber-500 text-white flex items-center justify-center text-sm font-bold">
                  {(user.display_name?.[0] || user.username?.[0] || '?').toUpperCase()}
                </div>
              )}
              <div className="min-w-0">
                <div className="text-sm font-semibold text-slate-800 dark:text-gray-100 truncate">{user.display_name || user.username}</div>
                <div className="text-xs text-slate-500 dark:text-gray-400">{score} 分 · {level.title}</div>
              </div>
            </div>
          )}

          <div className="soft-card p-2.5 space-y-1.5">
            <div className="px-2 text-[11px] font-semibold tracking-[0.14em] uppercase text-slate-500 dark:text-gray-400">导航</div>
            {PUBLIC_LINKS.map(renderMobileLink)}
          </div>

          {isAuthenticated && (
            <div className="soft-card p-2.5 space-y-1.5">
              <div className="px-2 text-[11px] font-semibold tracking-[0.14em] uppercase text-slate-500 dark:text-gray-400">我的</div>
              {MEMBER_LINKS.map(renderMobileLink)}
              {renderMobileLink({ to: '/profile', label: '个人中心' })}
              {showAdmin && renderMobileLink(ADMIN_LINK)}
            </div>
          )}
        </div>

        {isAuthenticated && (
           <div className="p-4 border-t border-amber-100/80 bg-white/55 dark:border-gray-700/80 dark:bg-gray-900/55">
             <button
                onClick={handleLogout}
               className="btn-danger w-full"
             >
                退出登录
              </button>
          </div>
        )}
        {!isAuthenticated && (
          <div className="p-4 border-t border-amber-100/80 bg-white/55 dark:border-gray-700/80 dark:bg-gray-900/55 space-y-2">
            <Link to="/login" onClick={() => setMenuOpen(false)} className="btn-secondary w-full">登录</Link>
            <Link to="/register" onClick={() => setMenuOpen(false)} className="btn-primary w-full">注册</Link>
          </div>
        )}
      </aside>
    </header>
  )
}
