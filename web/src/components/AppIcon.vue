<script setup lang="ts">
defineProps<{
  name: 'node' | 'user' | 'protocol' | 'status' | 'edit' | 'delete' | 'copy' | 'refresh' | 'search' | 'globe' | 'bolt' | 'key' | 'sun' | 'moon' | 'trash' | 'clock' | 'download' | 'sort' | 'sort-name' | 'chevron-down' | 'check' | 'lock' | 'alert' | string
  size?: number
}>()
</script>

<template>
  <svg :width="size ?? 16" :height="size ?? 16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
    <!-- globe -->
    <g v-if="name === 'globe' || name === 'node'">
      <circle cx="12" cy="12" r="10" />
      <path d="M2 12h20" />
      <path d="M12 2a15.3 15.3 0 0 1 4 10 15.3 15.3 0 0 1-4 10 15.3 15.3 0 0 1-4-10 15.3 15.3 0 0 1 4-10z" />
    </g>
    <!-- bolt -->
    <path v-else-if="name === 'bolt'" d="M13 2L3 14h9l-1 8 10-12h-9l1-8z" />
    <!-- key -->
    <g v-else-if="name === 'key'">
      <circle cx="8" cy="15" r="4" />
      <path d="m10.85 12.15 8.5-8.5" />
      <path d="m18 5 2 2" />
      <path d="m15 8 2 2" />
    </g>
    <!-- sun -->
    <g v-else-if="name === 'sun'">
      <circle cx="12" cy="12" r="4" />
      <path d="M12 2v2" /><path d="M12 20v2" /><path d="M4.93 4.93l1.41 1.41" /><path d="M17.66 17.66l1.41 1.41" /><path d="M2 12h2" /><path d="M20 12h2" /><path d="M6.34 17.66l-1.41 1.41" /><path d="M19.07 4.93l-1.41 1.41" />
    </g>
    <!-- moon -->
    <path v-else-if="name === 'moon'" d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" />
    <!-- trash / delete -->
    <g v-else-if="name === 'trash' || name === 'delete'">
      <polyline points="3 6 5 6 21 6" />
      <path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2" />
      <line x1="10" y1="11" x2="10" y2="17" /><line x1="14" y1="11" x2="14" y2="17" />
    </g>
    <!-- user -->
    <g v-else-if="name === 'user'">
      <path d="M20 21v-2a4 4 0 0 0-4-4H8a4 4 0 0 0-4 4v2" />
      <circle cx="12" cy="7" r="4" />
    </g>
    <g v-else-if="name === 'users'">
      <path d="M17 21v-2a4 4 0 0 0-4-4H5a4 4 0 0 0-4 4v2" /><circle cx="9" cy="7" r="4" />
      <path d="M23 21v-2a4 4 0 0 0-3-3.87" /><path d="M16 3.13a4 4 0 0 1 0 7.75" />
    </g>
    <!-- search -->
    <g v-else-if="name === 'search'">
      <circle cx="11" cy="11" r="8" /><line x1="21" y1="21" x2="16.65" y2="16.65" />
    </g>
    <!-- edit -->
    <g v-else-if="name === 'edit'">
      <path d="M11 4H4a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7" />
      <path d="M18.5 2.5a2.121 2.121 0 0 1 3 3L12 15l-4 1 1-4 9.5-9.5z" />
    </g>
    <g v-else-if="name === 'copy'">
      <rect x="9" y="9" width="13" height="13" rx="2" ry="2" />
      <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
    </g>
    <g v-else-if="name === 'refresh'">
      <polyline points="23 4 23 10 17 10" /><path d="M20.49 15a9 9 0 1 1-2.12-9.36L23 10" />
    </g>
    <!-- clock -->
    <g v-else-if="name === 'clock'">
      <circle cx="12" cy="12" r="10" /><polyline points="12 6 12 12 16 14" />
    </g>
    <!-- download -->
    <g v-else-if="name === 'download'">
      <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" /><polyline points="7 10 12 15 17 10" /><line x1="12" y1="15" x2="12" y2="3" />
    </g>
    <!-- sort (arrow-up-down) -->
    <g v-else-if="name === 'sort'">
      <path d="m21 16-4 4-4-4" /><path d="M17 20V4" /><path d="m3 8 4-4 4 4" /><path d="M7 4v16" />
    </g>
    <!-- sort-name (A→Z) -->
    <g v-else-if="name === 'sort-name'">
      <path d="M3 19L8 5l5 14" /><path d="M5.5 13.5h5" /><path d="m17.5 4v12" /><path d="m14.5 13 3 3 3-3" />
    </g>
    <!-- chevron-down -->
    <path v-else-if="name === 'chevron-down'" d="m6 9 6 6 6-6" />
    <!-- check -->
    <path v-else-if="name === 'check'" d="M20 6 9 17l-5-5" />
    <!-- lock -->
    <g v-else-if="name === 'lock'">
      <rect x="3" y="11" width="18" height="11" rx="2" /><path d="M7 11V7a5 5 0 0 1 10 0v4" />
    </g>
    <!-- alert (triangle) -->
    <g v-else-if="name === 'alert'">
      <path d="m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3Z" /><path d="M12 9v4" /><path d="M12 17h.01" />
    </g>
    <!-- status etc fallback -->
    <g v-else>
      <circle cx="12" cy="12" r="10" /><path d="M12 16v-4" /><path d="M12 8h.01" />
    </g>
  </svg>
</template>
