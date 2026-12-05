import React, { useLayoutEffect, useRef } from 'react'
import { Outlet, useLocation } from 'react-router-dom'
import Header from './Header'
import Footer from './Footer'

export default function MainLayout() {
  const { pathname } = useLocation()
  const main = useRef<HTMLElement>(null)
  const pagePath = pathname.replace(/^(\/profile\/[^/]+)\/edit\/?$/, '$1')
  const previousPath = useRef(pagePath)

  useLayoutEffect(() => {
    if (previousPath.current === pagePath) return
    previousPath.current = pagePath
    if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return
    const animation = main.current?.animate([{ opacity: 0.78 }, { opacity: 1 }], {
      duration: 230,
      easing: 'ease-out',
    })
    return () => animation?.cancel()
  }, [pagePath])

  return (
    <div className="app-shell flex flex-col w-full max-w-full relative">
      <Header />
      <div className="relative flex-1 w-full flex flex-col items-center min-w-0">
        <main ref={main} className="main-surface glass-baseline flex-1 flex flex-col min-w-0">
          <Outlet />
        </main>
      </div>
      <Footer />
    </div>
  )
}
