<script setup>
defineProps({ title: { type: String, required: true }, aside: { type: String, default: '' } })
</script>

<template>
  <div class="section-heading"><span class="heading-stroke"></span><h2>{{ title }}</h2><span class="heading-line"></span><small v-if="aside">{{ aside }}</small></div>
</template>
