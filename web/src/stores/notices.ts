import { defineStore } from "pinia";
import { ref } from "vue";

const displayTime = 6000; // ms

/** Short messages about what has just been done. Errors go next to their button. */
export const useNoticesStore = defineStore("notices", () => {
  const notices = ref<{ id: number; text: string }[]>([]);
  let last = 0;

  function add(text: string): void {
    const id = ++last;
    notices.value.push({ id, text });
    setTimeout(() => remove(id), displayTime);
  }

  function remove(id: number): void {
    notices.value = notices.value.filter((n) => n.id !== id);
  }

  return { notices, add, remove };
});
