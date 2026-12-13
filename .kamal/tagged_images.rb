# Kamal 2.12 excludes only its own repository's :<none>. Docker can also
# list digest-only references from another registry under the service label.
module TaggedImages
  def tagged_images
    filter = service_filter.join(" ")
    shell [ <<~SH ]
      set -e
      images=$(docker image ls #{filter} --format '{{.ID}} {{.Repository}}:{{.Tag}}')
      retained=$(docker container ls -a #{filter} --format '{{.Image}}')

      printf '%s\\n' "$images" | while read -r id tag; do
        case "$tag" in
          *':<none>'|'#{config.latest_image}') continue ;;
          '#{config.repository}:'*) ;;
          *) continue ;;
        esac
        for image in $retained; do
          if [ "$image" = "$id" ] || [ "$image" = "$tag" ]; then continue 2; fi
        done
        docker rmi "$tag"
      done
    SH
  end
end

Kamal::Commands::Prune.prepend(TaggedImages)
