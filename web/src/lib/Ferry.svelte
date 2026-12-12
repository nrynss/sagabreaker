<script lang="ts"></script>

<!-- A small two-colour woodcut, drawn in layers from the distant bank forward. -->
<svg aria-hidden="true" viewBox="0 0 400 240" preserveAspectRatio="xMidYMid slice">
  <defs>
    <linearGradient id="sky" x2="0" y2="1">
      <stop stop-color="#d6e1d3" /><stop offset="1" stop-color="#fff1cf" />
    </linearGradient>
    <path id="pine" d="M0 0l-6 19 4-2-8 17 5-2-9 18 12-3-1 9h6l-1-9 12 3-9-18 5 2-8-17 4 2Z" />
    <filter id="grain"><feTurbulence baseFrequency=".54" numOctaves="3" stitchTiles="stitch" /></filter>
  </defs>
  <path fill="url(#sky)" d="M0 0h400v240H0z" />
  <circle fill="#ea8856" cx="252" cy="78" r="37" />
  <path fill="#fff4df" d="M130 67l99-3 51 3-83 1Zm113 11 48-3 88 4-56 1Z" />
  <path fill="#a9bdb1" d="M0 40Q58 44 104 80T201 102Q272 123 335 74L400 57V150H0Z" />
  <path fill="#76988c" d="M0 54L83 94 160 117Q228 112 272 109T400 69V145H0Z" />
  <path fill="#49716b" d="M0 83 Q40 74 98 106T222 127Q334 103 400 93V145H0Z" />
  {#each Array(85) as _, i}
    <use
      href="#pine"
      fill="#345957"
      transform="translate({i * 5} {122 - ((i * 17) % 17.5) - Math.abs(i - 45) * 1.25}) scale({0.25 +
        Math.abs(40 - i) * 0.018})"
    />
  {/each}
  <path fill="#8bb0a6" d="M0 135H400V240H0Z" />
  <path fill="#f4daa2" d="m228 135 47 2-8 3 21 2-33 2 23 2-14 3 20 2-48 2 14-4-20-2 22-4-10-2 20-3Z" />
  {#each Array(75) as _, i}
    <path
      stroke={i % 3 ? '#d7ded0' : '#436960'}
      opacity=".72"
      d="M{(i * 47) % 399} {138 + ((i * 33) % 103)}h{8 + ((i * 31) % 38)}"
    />
  {/each}
  <g fill="#173d3f">
    <path d="M0 0H25Q43 67 118 118L92 121 161 141 0 150Z" />
    {#each Array(11) as _, i}
      <use href="#pine" transform="translate({i * 12} {i * 10 - 20}) scale({3.6 - i * 0.26})" />
    {/each}
    <path d="M400 69Q352 116 324 117L351 121 274 134H400Z" />
    {#each Array(8) as _, i}
      <use href="#pine" transform="translate({325 + i * 12} {97 - i * 12}) scale({0.66 + i * 0.2})" />
    {/each}
    <path d="M130 164H265L249 177H147Z" />
    <path d="M156 162V142H227V162Z" fill="#ffe1a9" />
    <path
      d="M151 140H233L229 146H154ZM159 149h9v10h-9Zm13 0h9v10h-9Zm13 0h9v10h-9Zm13 0h9v10h-9Zm13 0h9v10h-9Zm-24-26h12v17h-12z"
    />
    <path
      stroke="#173d3f"
      stroke-width="2"
      fill="none"
      d="M138 166V153H151M227 154H255V164M236 164V113L257 118 236 123"
    />
    <path fill="#d0663e" d="M237 114L256 118 237 122Z" />
    <path d="m148 181 108-2-80 6 50 1-81 4 19-4Z" opacity=".6" />
    <path d="M400 172Q325 211 275 203L312 209 158 240H400ZM0 181 114 199 75 202 222 240H0Z" />
    {#each Array(28) as _, i}
      <path d="M{i * 16} 247q-13 -24 {-7 - ((i * 13) % 19)} {-30 - Math.abs(i - 13) * 2}q8 19 13 53Z" />
    {/each}
  </g>
  <path
    d="M118 44q9-2 14 5 3-8 12-10M145 31q7-1 12 4 1-5 10-9M173 47q6-2 9 3 4-6 11-7"
    fill="none"
    stroke="#264747"
    stroke-width="2"
  />
  <path filter="url(#grain)" opacity=".24" d="M0 0h400v240H0z" />
</svg>
