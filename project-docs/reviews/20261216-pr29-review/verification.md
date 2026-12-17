# Canvas image workflow and site themes · December 16, 2026

## Changes

- Split canvas image generation, storyboard canvas and project gallery into separate views. The image view shows a large preview and keeps the generate action above the mobile navigation.
- Generation is idempotent per saved prompt, references, model, key, size and aspect ratio. Completed outputs remain recorded; retries only submit the remaining count. Blank shots do not block other shots. Failed shots are reported while later selected shots continue.
- Generated images can be opened full size, downloaded, used as a shot cover, or explicitly added as a reference to a new or current shot. Gemini references and OpenAI edits send the selected reference pixels. Image size and aspect ratio options follow the gateway's supported size tiers.
- The scene theme, pause state, and optional local-time preview are shared across the home page, login, docs, model plaza, profile, dashboard and application shell. Original blue is unchanged by default; theme accents are opt-in. Light, dark and system appearance persist site-wide.

## Verification

- Added regression tests for persisted image progress, blank shots, regenerated input changes, reference forwarding to both protocols and image aspect ratios.
- pnpm run build: i18n key checks, Vue typecheck and production build passed.
- pnpm run test:run: 442 files, 3,534 tests passed.
- Targeted ESLint across changed Vue and TypeScript files passed.
- go test -tags=unit ./... passed. No backend behavior changed.
- Chrome smoke with mocked API and image responses passed at 390×844 and 1440×844. Verified theme and manual clock persist across routes; light/dark selection crosses pages; no horizontal overflow or page errors; image A succeeds, B returns HTTP 503, retry sends only B, and the generated B image is sent as a single explicit reference for C. The retry quote reflects one image. Screenshots are attached.
- Live test-site smoke passed at 390px and 1440px for home theme and clock, docs search and model examples, and the guest canvas redirect. The served JavaScript and CSS asset checksums match the local build; the application health endpoint and binary checksum passed.
- No real image was generated and no balance was charged. No database, group permission, or pricing configuration was changed. PowerShell and database integration checks were unavailable.

The billing and monitoring observations attached during this work are separate from the canvas/theme changes and were not used to alter charging or monitoring logic.
