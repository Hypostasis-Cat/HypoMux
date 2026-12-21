// Verify what the WebView can render. The window, network charts and other
// workspaces share the palette and motion primitives in src/theme.
export default {
  rules: {
    "at-rule-no-unknown": true,
    "block-no-empty": true,
    "color-no-invalid-hex": true,
    "declaration-block-no-duplicate-properties": [true, { ignore: ["consecutive-duplicates-with-different-values"] }],
    "declaration-block-no-duplicate-custom-properties": true,
    "function-calc-no-unspaced-operator": true,
    "function-linear-gradient-no-nonstandard-direction": true,
    "keyframe-declaration-no-important": true,
    "media-feature-name-no-unknown": true,
    "no-duplicate-at-import-rules": true,
    "no-invalid-position-at-import-rule": true,
    "keyframe-block-no-duplicate-selectors": true,
    "no-irregular-whitespace": true,
    "property-no-unknown": true,
    "selector-pseudo-class-no-unknown": true,
    "selector-pseudo-element-no-unknown": true,
    "string-no-newline": true,
    "unit-no-unknown": true,
    "declaration-property-value-disallowed-list": {
      // Keep expensive layout/filter changes out of implicit transitions.
      "transition": [/^all\b/],
      "transition-property": [/\ball\b/],
      "animation-duration": [/^-[\d.]+m?s$/],
    },
  },
};
