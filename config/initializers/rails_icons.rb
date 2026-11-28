RailsIcons.configure do |config|
  config.default_library = "lucide"
  # config.default_variant = "" # Set a default variant for all libraries

  # Override Lucide defaults
  # config.libraries.lucide.default_variant = "" # Set a default variant for Lucide
  # config.libraries.lucide.exclude_variants = [] # Exclude specific variants

  config.libraries.lucide.outline.default.css = "icon"
  # config.libraries.lucide.outline.default.stroke_width = "1.5"
  # config.libraries.lucide.outline.default.data = {}

  config.libraries.merge!(
    brand: {
      # path: "app/assets/svg/icons/brand/",
      default: {
        css: "icon"
      }
    }

  )
end
