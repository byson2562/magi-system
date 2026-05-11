import type { Metadata } from 'next'
import './globals.css'

export const metadata: Metadata = {
  title: 'MAGI SYSTEM',
  description: 'Multi-Model AI Consensus System',
}

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="ja">
      <body>{children}</body>
    </html>
  )
}
