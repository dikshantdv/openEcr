/**
 * Design tokens.
 * Preflight stays off so antd's own base styles win.
 * @type {import('tailwindcss').Config}
 */
export default {
  content: ["./index.html", "./src/**/*.{ts,tsx}"],
  corePlugins: { preflight: false },
  theme: {
    extend: {
      colors: {
        navy: {
          DEFAULT: "#0D1245",
          50: "#EEEFF5",
          200: "#C3C6DA",
          500: "#3A4078",
          600: "#3A4078",
          700: "#23295C",
          800: "#161B52",
          900: "#0D1245",
        },
        ink: "#0D1245",
        muted: "#5A5F78",
        brick: { DEFAULT: "#C0443E", 50: "#FBEEED", 700: "#A8392F" },
        canvas: "#F5F6FA",
        paper: "#F7F8FC",
        surface: { 1: "#FFFFFF", 2: "#F1F2F8", 3: "#E4E6F0" },
        line: { DEFAULT: "#E0E2EC", soft: "#D2D5E4", hair: "#EBECF3" },
        status: {
          success: "#15795B",
          "success-fg": "#0F5E47",
          "success-tint": "#E6F4EF",
          warning: "#B7791F",
          "warning-fg": "#8A5A12",
          "warning-tint": "#FBF1DE",
          danger: "#C0443E",
          "danger-fg": "#A8392F",
          "danger-tint": "#FBEEED",
          info: "#3A4078",
          "info-fg": "#23295C",
          "info-tint": "#EEEFF5",
          neutral: "#5A5F78",
          "neutral-fg": "#3A3F58",
          "neutral-tint": "#F1F2F8",
        },
      },
      fontFamily: {
        sans: ["Inter", "system-ui", "-apple-system", "BlinkMacSystemFont", "Segoe UI", "sans-serif"],
        grotesk: ['"Space Grotesk"', "system-ui", "sans-serif"],
        display: ['"Cormorant Garamond"', "Georgia", "serif"],
        mono: ['"JetBrains Mono"', "ui-monospace", "SFMono-Regular", "Menlo", "monospace"],
      },
      borderRadius: { card: "16px" },
      maxWidth: { "screen-minus-240": "calc(100vw - 240px)" },
    },
  },
  plugins: [],
};
