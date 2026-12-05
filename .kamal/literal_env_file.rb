# Kamal 2.12 doubles backslashes, but Docker reads env-file values literally.
module LiteralDockerEnvFile
  private
    def escape_docker_env_file_value(value)
      raise ArgumentError, "Docker deployment secrets must be single-line" if value.to_s.match?(/[\r\n\x00]/)
      value.to_s
    end
end

Kamal::EnvFile.prepend(LiteralDockerEnvFile)
