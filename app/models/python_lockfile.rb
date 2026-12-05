# What uv.lock and requirements.txt readers share: normalized names and the match they report.
class PythonLockfile < Lockfile
  NAME = /[a-zA-Z0-9](?:[a-zA-Z0-9._-]*[a-zA-Z0-9])?/

  def self.normalize(name)
    name.downcase.gsub(/[-_.]+/, "-")
  end

  def initialize(entries, direct, issue)
    @packages = entries.group_by(&:first)
    @direct = direct || {}
    @issue = issue
  end

  def match(name)
    name = self.class.normalize(name)
    rows = @packages[name]
    return unless rows
    { locked_version: rows.filter_map(&:second).uniq.join(", "), direct: @direct[name], discovery_issue: @issue || rows.filter_map(&:third).first }
  end
end
