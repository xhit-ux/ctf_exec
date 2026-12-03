const parser = require('@typescript-eslint/parser')

module.exports = [{
  files: ['frontend/src/**/*.{ts,tsx}'],
  languageOptions: { parser },
  rules: {
    'no-debugger': 'error',
    'no-dupe-else-if': 'error',
    'no-unreachable': 'error',
    'no-unsafe-finally': 'error',
  },
}]
