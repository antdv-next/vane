<template>
  <div class="xc-splash" aria-hidden="true">
    <svg class="xc-splash-logo" viewBox="0 0 1024 1024">
      <defs>
        <linearGradient id="xcSplashTile" x1="512" y1="100" x2="512" y2="924" gradientUnits="userSpaceOnUse">
          <stop offset="0%" class="xc-splash-tile-from" stop-color="#17191E" />
          <stop offset="100%" class="xc-splash-tile-to" stop-color="#0E1014" />
        </linearGradient>
        <linearGradient id="xcSplashSheen" x1="0" y1="0" x2="1" y2="0">
          <stop offset="0%" stop-color="#FFFFFF" stop-opacity="0" />
          <stop offset="28%" class="xc-splash-sheen-tint" stop-color="#FFFFFF" />
          <stop offset="50%" stop-color="#FFFFFF" stop-opacity="0.72" />
          <stop offset="72%" class="xc-splash-sheen-tint" stop-color="#FFFFFF" />
          <stop offset="100%" stop-color="#FFFFFF" stop-opacity="0" />
        </linearGradient>
        <clipPath id="xcSplashTileClip">
          <path d="M 300 100 H 724 C 852 100 924 172 924 300 V 724 C 924 852 852 924 724 924 H 300 C 172 924 100 852 100 724 V 300 C 100 172 172 100 300 100 Z" />
        </clipPath>
      </defs>
      <g class="xc-splash-tile">
        <path d="M 300 100 H 724 C 852 100 924 172 924 300 V 724 C 924 852 852 924 724 924 H 300 C 172 924 100 852 100 724 V 300 C 100 172 172 100 300 100 Z" fill="url(#xcSplashTile)" />
        <path class="xc-splash-edge" d="M 300 100 H 724 C 852 100 924 172 924 300 V 724 C 924 852 852 924 724 924 H 300 C 172 924 100 852 100 724 V 300 C 100 172 172 100 300 100 Z" fill="none" stroke-width="10" />
      </g>
      <path
        class="xc-splash-mark"
        d="M 209.7 307.5 C 230.8 319.7 249.3 342.9 259.8 364.7 C 269.4 385.5 278.5 406.5 289.6 426.7 C 296.1 443.4 304.5 459.3 314.6 474.4 C 326.3 489.4 341.2 500.2 356.4 509.0 C 492.7 569.6 568.1 379.4 699.8 393.3 C 692.0 396.6 682.4 395.6 674.8 399.3 C 574.6 419.6 520.0 549.9 411.2 549.6 C 400.3 550.5 386.5 548.5 375.5 546.0 C 361.7 541.7 348.9 534.8 336.1 528.1 C 377.5 610.4 411.8 748.3 535.3 733.2 C 547.4 729.7 560.0 727.5 571.0 721.3 C 588.9 713.7 604.2 699.8 618.7 684.3 C 631.9 667.0 641.7 648.4 650.9 629.5 C 662.4 607.8 672.9 585.6 684.3 563.9 C 653.4 605.7 623.2 676.5 560.3 674.8 C 551.4 671.7 542.4 668.9 535.3 661.7 C 527.6 657.4 523.0 648.9 517.4 642.6 C 510.8 633.6 506.3 623.8 501.9 614.0 C 495.2 601.9 490.1 589.2 484.0 577.0 C 484.1 573.2 489.5 575.1 491.1 572.2 C 557.3 551.7 603.7 483.6 681.9 492.3 C 692.8 495.6 704.3 497.2 714.1 503.1 C 715.9 503.8 716.4 501.3 717.7 500.7 C 749.2 435.8 784.9 372.7 815.5 307.5 C 733.5 307.4 647.9 299.0 587.7 351.6 C 577.6 358.1 568.3 366.6 559.1 375.5 C 545.7 386.1 533.8 400.4 520.9 412.4 C 508.9 424.7 496.2 435.3 484.0 447.0 C 469.2 458.2 454.2 468.9 437.5 475.6 C 415.5 436.0 401.8 393.0 375.5 355.2 C 349.8 324.1 315.0 308.8 275.3 308.7 C 267.5 306.0 257.7 308.2 249.1 307.5 C 235.9 307.5 222.8 307.5 209.7 307.5 Z"
        fill="var(--vane-logo-mark, var(--ink, #FFFFFF))"
        fill-rule="evenodd"
      />
      <g clip-path="url(#xcSplashTileClip)">
        <rect class="xc-splash-sheen" x="-130" y="0" width="260" height="1024" fill="url(#xcSplashSheen)" />
      </g>
    </svg>
  </div>
</template>

<style scoped>
.xc-splash {
  width: 72px;
  height: 72px;
  border-radius: 20px;
}
.xc-splash-logo {
  display: block;
  width: 100%;
  height: 100%;
  overflow: visible;
}
.xc-splash-tile {
  transform-origin: 512px 512px;
  animation: xc-splash-pop 0.5s var(--ease) both;
}
.xc-splash-edge {
  stroke: var(--splash-tile-edge);
}
.xc-splash-tile-from {
  stop-color: var(--splash-tile-from);
}
.xc-splash-tile-to {
  stop-color: var(--splash-tile-to);
}
.xc-splash-sheen-tint {
  stop-color: var(--splash-sheen-tint-color);
  stop-opacity: var(--splash-sheen-tint);
}
.xc-splash-mark {
  transform-origin: 512px 512px;
  animation: xc-splash-mark-in 0.72s var(--ease) 0.22s both;
}
.xc-splash-sheen {
  transform: translateX(1300px) skewX(-18deg);
  animation: xc-splash-sheen 4.6s cubic-bezier(0.45, 0, 0.25, 1) 1.4s infinite;
}
@keyframes xc-splash-pop {
  from { opacity: 0; transform: scale(0.84); }
  to { opacity: 1; transform: none; }
}
@keyframes xc-splash-mark-in {
  from { opacity: 0; transform: scale(0.9) translateY(20px); }
  to { opacity: 1; transform: none; }
}
@keyframes xc-splash-sheen {
  0% { transform: translateX(-300px) skewX(-18deg); }
  34% { transform: translateX(1300px) skewX(-18deg); }
  100% { transform: translateX(1300px) skewX(-18deg); }
}
</style>
