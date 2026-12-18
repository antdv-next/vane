<script setup lang="ts">
import { Icon, addCollection, type IconifyJSON } from "@iconify/vue";
import rawLucide from "virtual:iconify-lucide";
import { Button, Tooltip } from "antdv-next";
import { computed } from "vue";
import { globalNotifCount, globalPendingCount, notificationsOpen, store, toggleNotifPanel } from "../store";

addCollection(rawLucide as unknown as IconifyJSON);

const title = computed(() =>
  globalPendingCount.value > 0
    ? `通知中心 · ${globalPendingCount.value} 项待审批`
    : globalNotifCount.value > 0
      ? `通知中心 · ${globalNotifCount.value} 条未读`
      : "通知中心",
);
</script>

<template>
  <Tooltip v-if="store.settings?.notifyInApp !== false" :title="title" :mouse-enter-delay="0.3">
    <Button
      type="text"
      class="xc-conv-tb"
      :class="{ 'is-on': notificationsOpen, 'is-pending': globalPendingCount > 0 }"
      aria-label="通知中心"
      :aria-pressed="notificationsOpen"
      @click="toggleNotifPanel()"
    >
      <Icon :icon="globalPendingCount > 0 ? 'lucide:bell-ring' : 'lucide:bell'" :width="15" :height="15" />
      <span
        v-if="globalNotifCount > 0"
        class="xc-conv-badge"
        :class="globalPendingCount > 0 ? 'is-warn' : 'is-ink'"
      >
        {{ globalNotifCount > 99 ? "99+" : globalNotifCount }}
      </span>
    </Button>
  </Tooltip>
</template>
