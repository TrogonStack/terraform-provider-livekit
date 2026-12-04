data "livekit_projects" "all" {}

output "project_urls" {
  value = { for p in data.livekit_projects.all.projects : p.name => p.url }
}
