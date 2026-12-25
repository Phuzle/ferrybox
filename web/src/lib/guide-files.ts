/// <reference types="vite/client" />
// The guides in docs/site, as Vite finds them at build time. Each one's
// text is a chunk of its own, read when it opens; titles and headings are in
// the dashboard's own code, for the command box (vite.config.ts makes them).
// Without Vite (the tests) there are none.

import type { GuideHead } from "@/lib/markdown"

const vite = !!import.meta.env?.MODE

const texts = vite ? import.meta.glob<string>("../../../docs/site/**/*.md", { query: "?raw", import: "default" }) : {}
const heads = vite ? import.meta.glob<GuideHead>("../../../docs/site/**/*.md", { query: "?guide-head", import: "default", eager: true }) : {}
const pictures = vite ? import.meta.glob<string>("../../../docs/site/**/*.{png,svg,jpg,jpeg,webp,gif}", { query: "?url", import: "default", eager: true }) : {}

const root = "../../../docs/site/"
const bySlug = <T>(files: Record<string, T>, ext = /\.md$/) => new Map(Object.entries(files).map(([path, x]) => [path.slice(root.length).replace(ext, ""), x]))

export const guideTexts = bySlug(texts)
export const guideHeads = bySlug(heads)
export const guidePictures = bySlug(pictures, /$^/)
