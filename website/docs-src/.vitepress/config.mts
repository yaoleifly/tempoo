import fs from 'node:fs'
import path from 'node:path'
import { defineConfig } from 'vitepress'

const SITE = 'https://alma.now/docs/'

/** `zh/features/herdr.md` → `zh/features/herdr`, `guide/index.md` → `guide/`: the URL alma.now serves. */
function cleanPath(relativePath: string): string {
  return relativePath.replace(/\.md$/, '').replace(/(^|\/)index$/, '$1')
}

/**
 * A page's own summary for search results, when its frontmatter has none:
 * the first paragraph of prose, without Markdown, cut near 155 characters.
 * Otherwise every page would carry the same site-wide description.
 */
function firstParagraph(file: string): string | undefined {
  let src: string
  try {
    src = fs.readFileSync(file, 'utf8')
  } catch {
    return undefined
  }
  src = src.replace(/^---\n[\s\S]*?\n---\n/, '')
  let inFence = false
  const para: string[] = []
  for (const raw of src.split('\n')) {
    const line = raw.trim()
    if (line.startsWith('```')) {
      inFence = !inFence
      continue
    }
    if (inFence) continue
    if (!line) {
      if (para.length) break
      continue
    }
    if (/^(#|\||<|:::|!\[|[-*+] |\d+\. |>)/.test(line)) {
      if (para.length) break
      continue
    }
    para.push(line)
  }
  let text = para
    .join(' ')
    .replace(/!\[[^\]]*\]\([^)]*\)/g, '')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/[*_`]/g, '')
    .replace(/\s+/g, ' ')
    .trim()
  // Search results fit about 155 Latin characters; a CJK one takes two.
  const width = (c: string) => (/[\u2e80-\u9fff\uff00-\uffef]/.test(c) ? 2 : 1)
  const chars = [...text]
  if (chars.reduce((w, c) => w + width(c), 0) < 16) return undefined
  let w = 0
  let end = chars.length
  for (let i = 0; i < chars.length; i++) {
    w += width(chars[i])
    if (w > 155) {
      end = i
      break
    }
  }
  if (end < chars.length) {
    let cut = chars.slice(0, end).join('')
    const space = cut.lastIndexOf(' ')
    if (space > cut.length * 0.65) cut = cut.slice(0, space)
    text = cut.replace(/[\s,;:，、；：。]+$/, '') + '…'
  }
  return text
}

export default defineConfig({
  title: 'Alma Docs',
  description: 'Documentation for Alma, the herdr GUI client for macOS, Windows, Linux, iPhone and Android, and a desktop AI chat app for every major model.',
  base: '/docs/',
  outDir: '../docs',
  // alma.now serves /docs/x and redirects /docs/x.html to it, so link the
  // clean URL and skip a redirect on every internal click and crawl.
  cleanUrls: true,

  transformPageData(pageData, { siteConfig }) {
    if (pageData.frontmatter.description) return
    const description = firstParagraph(path.join(siteConfig.srcDir, pageData.relativePath))
    if (description) pageData.description = description
  },

  // Per page: a canonical URL, share tags with the page's own title and
  // summary, and the other language's version of the same page.
  transformHead({ pageData, siteConfig, title, description }) {
    if (pageData.isNotFound) return []
    const rel = cleanPath(pageData.relativePath)
    const zh = rel.startsWith('zh/') || rel === 'zh/'
    const enRel = zh ? rel.slice(3) : rel
    const exists = (r: string) => {
      const base = path.join(siteConfig.srcDir, r)
      return r === '' || r.endsWith('/') ? fs.existsSync(path.join(base, 'index.md')) : fs.existsSync(base + '.md')
    }
    const head: [string, Record<string, string>][] = [
      ['link', { rel: 'canonical', href: SITE + rel }],
      ['meta', { property: 'og:type', content: 'article' }],
      ['meta', { property: 'og:url', content: SITE + rel }],
      ['meta', { property: 'og:title', content: title }],
      ['meta', { property: 'og:description', content: description }],
      ['meta', { property: 'og:locale', content: zh ? 'zh_CN' : 'en_US' }],
      ['meta', { name: 'twitter:title', content: title }],
      ['meta', { name: 'twitter:description', content: description }],
    ]
    if (exists(enRel) && exists('zh/' + enRel)) {
      head.push(
        ['link', { rel: 'alternate', hreflang: 'en', href: SITE + enRel }],
        ['link', { rel: 'alternate', hreflang: 'zh-CN', href: SITE + 'zh/' + enRel }],
        ['link', { rel: 'alternate', hreflang: 'x-default', href: SITE + enRel }],
      )
    }
    return head
  },

  head: [
    ['link', { rel: 'icon', href: '/docs/logo.png' }],
    ['meta', { property: 'og:site_name', content: 'Alma' }],
    ['meta', { property: 'og:image', content: 'https://alma.now/assets/og-alma.png' }],
    ['meta', { name: 'twitter:card', content: 'summary_large_image' }],
    ['meta', { name: 'twitter:image', content: 'https://alma.now/assets/og-alma.png' }],
  ],

  locales: {
    root: {
      label: 'English',
      lang: 'en',
      themeConfig: {
        nav: [
          { text: 'Guide', link: '/guide/' },
          { text: 'Features', link: '/features/' },
          { text: 'Providers', link: '/providers/' },
          { text: 'Plugins', link: '/plugins/' },
          { text: 'Settings', link: '/settings/' },
          { text: 'Contributors', link: '/contributors' },
          { text: 'Home', link: 'https://alma.now' },
        ],
        sidebar: {
          '/guide/': [
            {
              text: 'Getting Started',
              items: [
                { text: 'Introduction', link: '/guide/' },
                { text: 'Installation', link: '/guide/installation' },
                { text: 'Quick Start', link: '/guide/quick-start' },
                { text: 'Three Examples', link: '/guide/examples' },
              ]
            },
            {
              text: 'Basics',
              items: [
                { text: 'Chat Interface', link: '/guide/chat' },
                { text: 'Managing Threads', link: '/guide/threads' },
                { text: 'Keyboard Shortcuts', link: '/guide/shortcuts' },
              ]
            },
            {
              text: 'Anywhere',
              items: [
                { text: 'iPhone and Android', link: '/guide/mobile' },
                { text: 'Alma Server', link: '/guide/server' },
              ]
            },
            {
              text: 'Community',
              items: [
                { text: 'Contributors', link: '/contributors' },
                { text: 'Extension Privacy', link: '/privacy' },
              ]
            }
          ],
          '/features/': [
            {
              text: 'Core Features',
              items: [
                { text: 'Overview', link: '/features/' },
                { text: 'herdr GUI Client', link: '/features/herdr' },
                { text: 'Boards & Legion', link: '/features/legion' },
                { text: 'Memory System', link: '/features/memory' },
                { text: 'Tool Use', link: '/features/tools' },
                { text: 'Workspaces', link: '/features/workspaces' },
              ]
            },
            {
              text: 'Advanced Features',
              items: [
                { text: 'Artifacts & Preview', link: '/features/artifacts' },
                { text: 'MCP Integration', link: '/features/mcp' },
                { text: 'Prompts', link: '/features/prompts' },
                { text: 'Prompt Apps', link: '/features/prompt-apps' },
                { text: 'Skills', link: '/features/skills' },
                { text: 'Scheduled Tasks', link: '/features/scheduled-tasks' },
                { text: 'Team', link: '/features/team' },
                { text: 'Extended Thinking', link: '/features/reasoning' },
                { text: 'Browser Extension', link: '/features/chrome-relay' },
              ]
            }
          ],
          '/providers/': [
            {
              text: 'AI Providers',
              items: [
                { text: 'Overview', link: '/providers/' },
                { text: 'OpenAI', link: '/providers/openai' },
                { text: 'Anthropic', link: '/providers/anthropic' },
                { text: 'Google Gemini', link: '/providers/google' },
                { text: 'DeepSeek', link: '/providers/deepseek' },
                { text: 'Azure OpenAI', link: '/providers/azure' },
                { text: 'OpenRouter', link: '/providers/openrouter' },
                { text: 'Custom Providers', link: '/providers/custom' },
              ]
            }
          ],
          '/settings/': [
            {
              text: 'Settings',
              items: [
                { text: 'Overview', link: '/settings/' },
                { text: 'General', link: '/settings/general' },
                { text: 'Providers', link: '/settings/providers' },
                { text: 'Chat', link: '/settings/chat' },
                { text: 'Prompts', link: '/settings/prompts' },
                { text: 'Memory', link: '/settings/memory' },
                { text: 'MCP Servers', link: '/settings/mcp' },
                { text: 'Skills', link: '/settings/skills' },
                { text: 'Workspace', link: '/settings/workspace' },
                { text: 'Speech', link: '/settings/whisper' },
                { text: 'Web Search', link: '/settings/websearch' },
                { text: 'User Interface', link: '/settings/ui' },
                { text: 'Color Scheme', link: '/settings/themes' },
                { text: 'Network', link: '/settings/network' },
                { text: 'Keybindings', link: '/settings/keybindings' },
                { text: 'About', link: '/settings/about' },
              ]
            }
          ],
          '/plugins/': [
            {
              text: 'Getting Started',
              items: [
                { text: 'Overview', link: '/plugins/' },
                { text: 'Quick Start', link: '/plugins/getting-started' },
              ]
            },
            {
              text: 'API Reference',
              items: [
                { text: 'Full API Reference', link: '/plugins/api-reference' },
                { text: 'Hooks & Events', link: '/plugins/hooks-events' },
                { text: 'UI API', link: '/plugins/ui-api' },
              ]
            },
            {
              text: 'Examples',
              items: [
                { text: 'Plugin Examples', link: '/plugins/examples' },
              ]
            }
          ],
        },
      }
    },
    zh: {
      label: '中文',
      lang: 'zh-CN',
      description: 'Alma 文档：macOS、Windows、Linux、iPhone 和 Android 上的 herdr 图形客户端，也是支持所有主流模型的桌面 AI 对话应用。',
      link: '/zh/',
      themeConfig: {
        nav: [
          { text: '指南', link: '/zh/guide/' },
          { text: '功能', link: '/zh/features/' },
          { text: '服务商', link: '/zh/providers/' },
          { text: '设置', link: '/zh/settings/' },
          { text: '贡献者', link: '/zh/contributors' },
          { text: '首页', link: 'https://alma.now' },
        ],
        sidebar: {
          '/zh/guide/': [
            {
              text: '开始使用',
              items: [
                { text: '简介', link: '/zh/guide/' },
                { text: '安装', link: '/zh/guide/installation' },
                { text: '快速开始', link: '/zh/guide/quick-start' },
                { text: '跟着做：三个例子', link: '/zh/guide/examples' },
              ]
            },
            {
              text: '基础',
              items: [
                { text: '聊天界面', link: '/zh/guide/chat' },
                { text: '管理对话', link: '/zh/guide/threads' },
                { text: '快捷键', link: '/zh/guide/shortcuts' },
              ]
            },
            {
              text: '随处使用',
              items: [
                { text: 'iPhone 和 Android', link: '/zh/guide/mobile' },
                { text: 'Alma Server', link: '/zh/guide/server' },
              ]
            },
            {
              text: '社区',
              items: [
                { text: '贡献者', link: '/zh/contributors' },
                { text: '扩展隐私政策', link: '/zh/privacy' },
              ]
            }
          ],
          '/zh/features/': [
            {
              text: '核心功能',
              items: [
                { text: '概览', link: '/zh/features/' },
                { text: 'herdr 图形客户端', link: '/zh/features/herdr' },
                { text: '看板与军团', link: '/zh/features/legion' },
                { text: '记忆系统', link: '/zh/features/memory' },
                { text: '工具使用', link: '/zh/features/tools' },
                { text: '工作区', link: '/zh/features/workspaces' },
              ]
            },
            {
              text: '高级功能',
              items: [
                { text: 'Artifacts 预览', link: '/zh/features/artifacts' },
                { text: 'MCP 集成', link: '/zh/features/mcp' },
                { text: 'Prompts', link: '/zh/features/prompts' },
                { text: 'Prompt Apps', link: '/zh/features/prompt-apps' },
                { text: 'Skills', link: '/zh/features/skills' },
                { text: '定时任务', link: '/zh/features/scheduled-tasks' },
                { text: '团队', link: '/zh/features/team' },
                { text: '深度思考', link: '/zh/features/reasoning' },
                { text: '浏览器扩展', link: '/zh/features/chrome-relay' },
              ]
            }
          ],
          '/zh/providers/': [
            {
              text: 'AI 服务商',
              items: [
                { text: '概览', link: '/zh/providers/' },
                { text: 'OpenAI', link: '/zh/providers/openai' },
                { text: 'Anthropic', link: '/zh/providers/anthropic' },
                { text: 'Google Gemini', link: '/zh/providers/google' },
                { text: 'DeepSeek', link: '/zh/providers/deepseek' },
                { text: 'Azure OpenAI', link: '/zh/providers/azure' },
                { text: 'OpenRouter', link: '/zh/providers/openrouter' },
                { text: '自定义服务商', link: '/zh/providers/custom' },
              ]
            }
          ],
          '/zh/settings/': [
            {
              text: '设置',
              items: [
                { text: '概览', link: '/zh/settings/' },
                { text: '通用', link: '/zh/settings/general' },
                { text: '提供商', link: '/zh/settings/providers' },
                { text: '聊天', link: '/zh/settings/chat' },
                { text: '快捷提示', link: '/zh/settings/prompts' },
                { text: '记忆', link: '/zh/settings/memory' },
                { text: 'MCP 服务器', link: '/zh/settings/mcp' },
                { text: '技能', link: '/zh/settings/skills' },
                { text: '工作区', link: '/zh/settings/workspace' },
                { text: '语音', link: '/zh/settings/whisper' },
                { text: '网络搜索', link: '/zh/settings/websearch' },
                { text: '用户界面', link: '/zh/settings/ui' },
                { text: '配色方案', link: '/zh/settings/themes' },
                { text: '网络', link: '/zh/settings/network' },
                { text: '快捷键', link: '/zh/settings/keybindings' },
                { text: '关于', link: '/zh/settings/about' },
              ]
            }
          ],
        },
        outlineTitle: '本页目录',
        lastUpdatedText: '最后更新',
        docFooter: {
          prev: '上一页',
          next: '下一页'
        },
      }
    }
  },

  themeConfig: {
    logo: '/logo.png',
    siteTitle: 'Alma',

    socialLinks: [
      { icon: 'github', link: 'https://github.com/yetone/alma' },
      { icon: 'discord', link: 'https://discord.gg/h5brCvjVDM' },
    ],

    footer: {
      copyright: 'Copyright © 2025–2026 Alma'
    },

    search: {
      provider: 'local'
    },
  },
})
