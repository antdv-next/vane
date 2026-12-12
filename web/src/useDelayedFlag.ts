import { onBeforeUnmount, ref, watch, type Ref } from "vue";

export function useDelayedFlag(source: Ref<boolean>, delay = 150): Ref<boolean> {
  const visible = ref(false);
  let timer: ReturnType<typeof setTimeout> | undefined;
  watch(
    source,
    (value) => {
      clearTimeout(timer);
      if (!value) {
        visible.value = false;
        return;
      }
      timer = setTimeout(() => {
        visible.value = true;
      }, delay);
    },
    { immediate: true },
  );
  onBeforeUnmount(() => clearTimeout(timer));
  return visible;
}
